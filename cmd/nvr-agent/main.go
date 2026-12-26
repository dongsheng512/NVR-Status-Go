// Command nvr-agent runs scheduled NVR scans headlessly and exposes the
// latest results as /healthz and Prometheus /metrics.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	mathrand "math/rand/v2"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nvrstatus/internal/config"
	"nvrstatus/internal/model"
	"nvrstatus/internal/monitor"
	"nvrstatus/internal/report"
	"nvrstatus/internal/scan"
	"nvrstatus/internal/util"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

type agentArgs struct {
	profile       string
	configPath    string
	listen        string
	token         string
	interval      time.Duration
	once          bool
	webhook       string
	noSearch      bool
	deep          bool
	deviceWorkers int
	workers       int
	lookback      int
	avSeconds     int
	avWorkers     int
	// set records flags explicitly provided on the command line, so profile
	// settings are kept when a flag is omitted.
	set map[string]bool
}

func parseArgs(argv []string) (*agentArgs, error) {
	a := &agentArgs{
		listen:        "127.0.0.1:9101",
		interval:      30 * time.Minute,
		deviceWorkers: 2,
		workers:       8,
		lookback:      60,
		avSeconds:     6,
		avWorkers:     2,
	}
	fs := flag.NewFlagSet("nvr-agent", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.StringVar(&a.profile, "profile", "", "profiles.json 档案名（默认当前档案）")
	fs.StringVar(&a.configPath, "config", "", "legacy nvr_config.json 路径")
	fs.StringVar(&a.listen, "listen", "127.0.0.1:9101", "HTTP 监听地址")
	fs.StringVar(&a.token, "token", "", "HTTP 访问令牌（监听非回环地址时留空会自动生成）")
	fs.DurationVar(&a.interval, "interval", 30*time.Minute, "巡检间隔")
	fs.BoolVar(&a.once, "once", false, "只巡检一次后退出")
	fs.StringVar(&a.webhook, "webhook", "", "巡检完成后的 Webhook URL（POST JSON）")
	fs.BoolVar(&a.noSearch, "no-search", false, "跳过 CMSearch 落盘检查")
	fs.BoolVar(&a.deep, "deep-av-check", false, "启用深度音视频抽检")
	fs.IntVar(&a.deviceWorkers, "device-workers", 2, "设备并发数(1-4)")
	fs.IntVar(&a.workers, "workers", 8, "单设备落盘检查并发数")
	fs.IntVar(&a.lookback, "lookback", 60, "落盘检查窗口(分钟)")
	fs.IntVar(&a.avSeconds, "av-seconds", 6, "每路抽检时长(秒)")
	fs.IntVar(&a.avWorkers, "av-workers", 2, "每设备抽检并发数")
	if err := fs.Parse(argv); err != nil {
		return nil, err
	}
	if a.interval <= 0 {
		return nil, fmt.Errorf("巡检间隔必须大于 0（当前 %s）", a.interval)
	}
	a.set = map[string]bool{}
	fs.Visit(func(f *flag.Flag) { a.set[f.Name] = true })
	return a, nil
}

func run(argv []string) int {
	a, err := parseArgs(argv)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	if a.webhook != "" {
		if err := validateWebhookURL(a.webhook); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}

	devices, name, profileOpts, err := loadConfig(a.configPath, a.profile)
	if err != nil {
		fmt.Fprintln(os.Stderr, "读取配置失败:", err)
		return 1
	}
	if len(devices) == 0 {
		fmt.Fprintln(os.Stderr, "没有可巡检设备")
		return 1
	}
	opts := resolveOptions(a, profileOpts)

	// SIGTERM/SIGINT must abort the running round instead of waiting for it:
	// the context reaches every ISAPI request and kills ffmpeg children.
	ctx, signalExit, stopSignals := util.SignalContext()
	defer stopSignals()

	mon := monitor.New()
	agent := &agentRun{
		runner: scan.NewRunner(scan.Options{
			Quiet:           false,
			DefaultSaveRoot: filepath.Join(config.AppDataDir(), "av_samples"),
		}),
		mon:           mon,
		devices:       devices,
		opts:          opts,
		name:          name,
		webhook:       a.webhook,
		webhookClient: newWebhookClient(),
		render:        a.once,
		out:           os.Stdout,
		errOut:        os.Stderr,
	}
	defer agent.close()

	if a.once {
		agent.scanOnce(ctx)
		if code := signalExit(); code != 0 {
			return code
		}
		return onceExitCode(mon.Snapshot().Reports)
	}

	rawToken := tokenFromFlagOrEnv(a.token, a.set["token"], os.Getenv)
	token, err := resolveToken(os.Stdout, a.listen, rawToken)
	if err != nil {
		fmt.Fprintln(os.Stderr, "监听地址无效:", err)
		return 1
	}

	ln, err := net.Listen("tcp", a.listen)
	if err != nil {
		fmt.Fprintln(os.Stderr, "HTTP 监听失败:", err)
		return 1
	}
	server := &http.Server{
		Addr:              a.listen,
		Handler:           monitor.HandlerWith(mon, monitor.Options{Token: token}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	serveErr := make(chan error, 1)
	go func() {
		fmt.Printf("NVR agent 监听 %s，间隔 %s\n", a.listen, a.interval)
		if err := server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
	}()

	return runDaemon(ctx, a.interval, server, serveErr, agent.scanOnce, signalExit, os.Stdout, os.Stderr)
}

func runDaemon(
	ctx context.Context,
	interval time.Duration,
	server *http.Server,
	serveErr <-chan error,
	scanFn func(context.Context) bool,
	signalExit func() int,
	out io.Writer,
	errOut io.Writer,
) int {
	scanCtx, cancelScan := context.WithCancel(ctx)
	defer cancelScan()

	scanDone := make(chan struct{})
	go func() {
		defer close(scanDone)
		if scanCtx.Err() != nil {
			return
		}
		scanFn(scanCtx)
		if scanCtx.Err() != nil {
			return
		}
		timer := time.NewTimer(interval)
		defer timer.Stop()
		for {
			select {
			case <-scanCtx.Done():
				return
			case <-timer.C:
				if scanCtx.Err() != nil {
					return
				}
				scanFn(scanCtx)
				if scanCtx.Err() != nil {
					return
				}
				timer.Reset(interval)
			}
		}
	}()

	var failed bool
	select {
	case <-ctx.Done():
	case err := <-serveErr:
		failed = true
		fmt.Fprintln(errOut, "HTTP 服务失败:", err)
	}
	cancelScan()
	<-scanDone
	if server != nil {
		shutdownServer(server, 5*time.Second)
	}
	if failed {
		return 1
	}
	fmt.Fprintln(out, "已停止")
	if signalExit != nil {
		return signalExit()
	}
	return 0
}

func shutdownServer(server *http.Server, timeout time.Duration) {
	shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		_ = server.Close()
	}
}

func tokenFromFlagOrEnv(flagVal string, flagSet bool, getenv func(string) string) string {
	if flagSet || flagVal != "" {
		return flagVal
	}
	if getenv == nil {
		return ""
	}
	return getenv("NVR_AGENT_TOKEN")
}

// agentRun is one agent process worth of state, split out from main so the
// round logic (metrics update, webhook ordering, cancellation) can be tested.
type agentRun struct {
	runner        *scan.Runner
	mon           *monitor.Monitor
	devices       []model.Device
	opts          model.ScanOptions
	name          string
	webhook       string
	webhookClient *http.Client
	render        bool
	out           io.Writer
	errOut        io.Writer

	// scan and notify are injection seams for tests; nil means the real thing.
	scan   func(ctx context.Context) []model.Report
	notify func(snap monitor.Snapshot)
}

func (a *agentRun) close() {
	if a.webhookClient != nil {
		a.webhookClient.CloseIdleConnections()
	}
}

// scanOnce runs one inspection round. It returns false when ctx was cancelled,
// leaving metrics and the webhook untouched so a half-finished round cannot
// masquerade as a real result.
func (a *agentRun) scanOnce(ctx context.Context) bool {
	start := time.Now()
	fmt.Fprintf(a.out, "[%s] 巡检 %s（%d 台，设备并发 %d）…\n",
		start.Format("15:04:05"), a.name, len(a.devices), a.opts.DeviceWorkers)

	reps := a.runScan(ctx)
	if ctx.Err() != nil {
		fmt.Fprintf(a.errOut, "[%s] 巡检已中断，本轮不更新指标、不发送 Webhook。\n",
			time.Now().Format("15:04:05"))
		return false
	}

	dur := time.Since(start)
	a.mon.Update(reps, dur)
	ok := 0
	for _, r := range reps {
		if r.Error == "" {
			ok++
		}
	}
	fmt.Fprintf(a.out, "[%s] 完成：%d/%d 台成功，耗时 %s\n", time.Now().Format("15:04:05"), ok, len(reps), dur.Round(time.Millisecond))
	if a.render {
		report.RenderAll(a.out, reps, false)
	}
	if a.webhook != "" {
		// Deliberately synchronous: --once returns right after this call, so a
		// detached goroutine would be killed before the POST goes out.
		a.send(ctx, a.mon.Snapshot())
	}
	return true
}

func (a *agentRun) runScan(ctx context.Context) []model.Report {
	if a.scan != nil {
		return a.scan(ctx)
	}
	return a.runner.QueueCtx(ctx, a.devices, a.opts, func(p model.Progress) {
		if p.Message != "" {
			fmt.Fprintln(a.errOut, "  ·", p.Message)
		}
	}, nil)
}

func (a *agentRun) send(ctx context.Context, snap monitor.Snapshot) {
	if a.notify != nil {
		a.notify(snap)
		return
	}
	if a.webhookClient == nil {
		a.webhookClient = newWebhookClient()
	}
	status, err := postWebhookWithContext(ctx, a.webhookClient, a.webhook, snap, webhookBackoff)
	if err != nil {
		fmt.Fprintln(a.errOut, "Webhook 失败:", err)
		return
	}
	fmt.Fprintf(a.out, "Webhook 已发送：HTTP %d\n", status)
}

// resolveToken decides the HTTP token. Binding to a non-loopback address
// exposes device names, IPs and channel names to anyone who can reach the port,
// so an explicit token is used when given and a throwaway one is generated
// otherwise. Loopback keeps working without a token.
func resolveToken(out io.Writer, listen, token string) (string, error) {
	loop, err := isLoopbackAddr(listen)
	if err != nil {
		return "", err
	}
	raw := token
	token = strings.TrimSpace(token)
	if raw != "" && token == "" {
		return "", errors.New("访问令牌不能为空白字符")
	}
	if token != "" || loop {
		return token, nil
	}
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	token = hex.EncodeToString(buf)
	fmt.Fprintf(out, "⚠️ 监听地址 %s 不是回环地址，已生成本次启动有效的访问令牌：\n"+
		"    %s\n"+
		"    访问 /healthz、/metrics、/api/reports 需带 Authorization: Bearer <令牌>；\n"+
		"    如需固定令牌，下次用 --token 指定。\n", listen, token)
	return token, nil
}

// isLoopbackAddr reports whether addr only accepts connections from this host.
// An empty host (":9101") means all interfaces and is therefore not loopback.
func isLoopbackAddr(addr string) (bool, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false, err
	}
	if host == "" {
		return false, nil
	}
	if strings.EqualFold(host, "localhost") {
		return true, nil
	}
	ip := net.ParseIP(host)
	if ip == nil {
		// Non-IP hostnames (e.g. monitor.internal) are treated as non-loopback
		// so resolveToken enforces bearer-token protection rather than rejecting.
		return false, nil
	}
	return ip.IsLoopback(), nil
}

func onceExitCode(reports []model.Report) int {
	hasSevere := false
	for _, r := range reports {
		if r.Error != "" {
			return 1
		}
		if r.Health.Status == "严重" {
			hasSevere = true
		}
	}
	if hasSevere {
		return 2
	}
	return 0
}

func loadConfig(configPath, profile string) ([]model.Device, string, model.ScanOptions, error) {
	if configPath != "" {
		data, err := os.ReadFile(configPath)
		if err != nil {
			return nil, "", model.DefaultScanOptions(), err
		}
		var legacy struct {
			Devices []model.Device `json:"devices"`
		}
		if err := json.Unmarshal(data, &legacy); err != nil {
			return nil, "", model.DefaultScanOptions(), err
		}
		return legacy.Devices, filepath.Base(configPath), model.DefaultScanOptions(), nil
	}
	st := config.New("")
	if err := st.LoadErr(); err != nil {
		return nil, "", model.DefaultScanOptions(), err
	}
	name := profile
	if name == "" {
		name = st.ActiveName()
	} else {
		found := false
		for _, p := range st.ListProfiles() {
			if p == name {
				found = true
				break
			}
		}
		if !found {
			return nil, "", model.DefaultScanOptions(), fmt.Errorf("档案 %q 不存在", name)
		}
	}
	prof, err := st.GetProfile(name)
	if err != nil {
		return nil, "", model.DefaultScanOptions(), err
	}
	devices, err := st.ResolveDevices(name)
	if err != nil {
		return nil, "", model.DefaultScanOptions(), err
	}
	return devices, name, prof.ScanOptions, nil
}

// resolveOptions starts from the profile's scan_options so the scheduled agent
// behaves like the GUI, then applies only flags the user actually provided.
func resolveOptions(a *agentArgs, profileOpts model.ScanOptions) model.ScanOptions {
	opts := profileOpts
	if a.set == nil {
		return opts
	}
	if a.set["no-search"] {
		opts.NoSearch = a.noSearch
	}
	if a.set["deep-av-check"] {
		opts.DeepAVCheck = a.deep
	}
	if a.set["device-workers"] {
		opts.DeviceWorkers = a.deviceWorkers
	}
	if a.set["workers"] {
		opts.Workers = a.workers
	}
	if a.set["lookback"] {
		opts.Lookback = a.lookback
	}
	if a.set["av-seconds"] {
		opts.AVSeconds = a.avSeconds
	}
	if a.set["av-workers"] {
		opts.AVWorkers = a.avWorkers
	}
	return opts
}

func webhookPayload(snap monitor.Snapshot) ([]byte, error) {
	return json.Marshal(map[string]any{
		"scanned_at": snap.ScannedAt,
		"healthy":    snap.Healthy(),
		"reports":    snap.Reports,
	})
}

// webhookBackoff is how long to wait before each retry: 3 attempts total.
// Overridable in tests.
var webhookBackoff = []time.Duration{time.Second, 2 * time.Second}

func validateWebhookURL(rawURL string) error {
	u, err := neturl.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("Webhook URL 无效: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("Webhook URL 必须是 http(s) 地址: %s", rawURL)
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && isBlockedWebhookIP(ip) {
		return fmt.Errorf("Webhook URL 不允许指向链路本地或元数据地址: %s", rawURL)
	}
	return nil
}

func isBlockedWebhookIP(ip net.IP) bool {
	return ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()
}

const webhookUserAgent = "nvr-agent"

func newWebhookClient() *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	// Disable proxy env vars so webhook requests cannot bypass DialContext SSRF checks.
	tr.Proxy = nil
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		for _, ipAddr := range ips {
			if isBlockedWebhookIP(ipAddr.IP) {
				return nil, fmt.Errorf("Webhook 目标解析到受限地址 %s", ipAddr.IP)
			}
		}
		var lastErr error
		for _, ipAddr := range ips {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ipAddr.IP.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, fmt.Errorf("无法解析 Webhook 主机 %s", host)
	}
	return &http.Client{
		Timeout:   10 * time.Second,
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func retryDelay(base time.Duration) time.Duration {
	if base <= 0 {
		return 0
	}
	jitter := time.Duration(mathrand.Int64N(int64(base/4) + 1))
	return base + jitter
}

func postWebhook(url string, snap monitor.Snapshot) (int, error) {
	return postWebhookCtx(context.Background(), url, snap)
}

func postWebhookCtx(ctx context.Context, url string, snap monitor.Snapshot) (int, error) {
	client := newWebhookClient()
	defer client.CloseIdleConnections()
	return postWebhookWithContext(ctx, client, url, snap, webhookBackoff)
}

// postWebhookWith POSTs the payload, retrying on transport errors and on
// 5xx/429. A 4xx means the receiver rejected the payload itself, so retrying
// would only repeat the same rejection.
func postWebhookWith(client *http.Client, url string, snap monitor.Snapshot, backoff []time.Duration) (int, error) {
	return postWebhookWithContext(context.Background(), client, url, snap, backoff)
}

func postWebhookWithContext(ctx context.Context, client *http.Client, url string, snap monitor.Snapshot, backoff []time.Duration) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := validateWebhookURL(url); err != nil {
		return 0, err
	}
	body, err := webhookPayload(snap)
	if err != nil {
		return 0, err
	}
	var lastStatus int
	var lastErr error
	for attempt := 0; attempt <= len(backoff); attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(retryDelay(backoff[attempt-1]))
			select {
			case <-ctx.Done():
				timer.Stop()
				return lastStatus, ctx.Err()
			case <-timer.C:
			}
		}
		if err := ctx.Err(); err != nil {
			return lastStatus, err
		}
		status, err := postOnce(ctx, client, url, body)
		lastStatus, lastErr = status, err
		if err == nil {
			if status < 300 {
				return status, nil
			}
			if status < 400 {
				return status, fmt.Errorf("Webhook 拒绝跟随重定向 HTTP %d", status)
			}
			if status < 500 && status != http.StatusTooManyRequests {
				// The receiver rejected the payload itself; retrying would just
				// repeat the same rejection.
				return status, fmt.Errorf("Webhook 返回 HTTP %d（不重试）", status)
			}
		}
	}
	if lastErr != nil {
		return lastStatus, lastErr
	}
	return lastStatus, fmt.Errorf("Webhook 返回 HTTP %d", lastStatus)
}

func postOnce(ctx context.Context, client *http.Client, url string, body []byte) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", webhookUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	// Drain so the connection can be reused, then close.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}
