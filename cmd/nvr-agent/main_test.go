package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"nvrstatus/internal/model"
	"nvrstatus/internal/monitor"
)

func quietAgent(mon *monitor.Monitor) *agentRun {
	return &agentRun{
		mon:     mon,
		devices: []model.Device{{IP: "192.0.2.11", Username: "admin"}},
		opts:    model.DefaultScanOptions(),
		name:    "示例档案",
		out:     io.Discard,
		errOut:  io.Discard,
	}
}

// TestScanOnceSendsWebhookBeforeReturning is the regression test for
// "--once --webhook exits before the POST goes out": the webhook must be
// dispatched synchronously, i.e. already done when scanOnce returns.
//
// GOMAXPROCS(1) makes the race deterministic: with a detached goroutine the
// counter is still 0 at the assertion point because the goroutine cannot run
// until the current goroutine yields.
func TestScanOnceSendsWebhookBeforeReturning(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))

	a := quietAgent(monitor.New())
	a.webhook = "http://192.0.2.99/hook" // never dialled: notify is injected
	calls := 0
	a.scan = func(context.Context) []model.Report {
		return []model.Report{{DeviceName: "NVR-A"}}
	}
	a.notify = func(monitor.Snapshot) { calls++ }

	if ok := a.scanOnce(context.Background()); !ok {
		t.Fatal("未取消时 scanOnce 应返回 true")
	}
	if calls != 1 {
		t.Fatalf("Webhook 调用次数 = %d, 期望 1（必须在返回前同步发送）", calls)
	}
}

// TestScanOnceSkipsMetricsAndWebhookOnCancel: a cancelled round must not
// publish half-finished results as if they were real.
func TestScanOnceSkipsMetricsAndWebhookOnCancel(t *testing.T) {
	mon := monitor.New()
	a := quietAgent(mon)
	a.webhook = "http://192.0.2.99/hook"
	calls := 0

	ctx, cancel := context.WithCancel(context.Background())
	a.scan = func(context.Context) []model.Report {
		cancel()
		return []model.Report{{Error: "scan cancelled"}}
	}
	a.notify = func(monitor.Snapshot) { calls++ }

	if ok := a.scanOnce(ctx); ok {
		t.Fatal("取消后 scanOnce 应返回 false")
	}
	if calls != 0 {
		t.Fatalf("取消后不应发送 Webhook，实际调用 %d 次", calls)
	}
	if snaps := mon.Snapshot(); len(snaps.Reports) != 0 {
		t.Fatalf("取消后不应更新指标，实际有 %d 条报告", len(snaps.Reports))
	}
}

// TestScanOnceWithoutWebhookDoesNotNotify: no webhook configured, no request.
func TestScanOnceWithoutWebhookDoesNotNotify(t *testing.T) {
	a := quietAgent(monitor.New())
	calls := 0
	a.scan = func(context.Context) []model.Report { return []model.Report{{DeviceName: "NVR-A"}} }
	a.notify = func(monitor.Snapshot) { calls++ }

	if ok := a.scanOnce(context.Background()); !ok {
		t.Fatal("未取消时 scanOnce 应返回 true")
	}
	if calls != 0 {
		t.Fatalf("未配置 Webhook 却发送了 %d 次", calls)
	}
}

// TestPostWebhookPayload checks the JSON contract and that the body is drained
// so the connection can be reused.
func TestPostWebhookPayload(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q", ct)
		}
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &got); err != nil {
			t.Errorf("解析 JSON 失败: %v", err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	snap := monitor.Snapshot{
		ScannedAt: time.Unix(1700000000, 0).UTC(),
		Duration:  1.5,
		Reports:   []model.Report{{DeviceName: "NVR-A"}},
	}
	status, err := postWebhook(srv.URL, snap)
	if err != nil {
		t.Fatalf("postWebhook: %v", err)
	}
	if status != http.StatusNoContent {
		t.Fatalf("status = %d", status)
	}
	if got["healthy"] != true {
		t.Fatalf("healthy = %v, 期望 true", got["healthy"])
	}
	reports, ok := got["reports"].([]any)
	if !ok || len(reports) != 1 {
		t.Fatalf("reports = %#v", got["reports"])
	}
}

func TestPostWebhookRetriesOn5xx(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts < 3 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	status, err := postWebhookWith(srv.Client(), srv.URL, monitor.Snapshot{},
		[]time.Duration{time.Millisecond, time.Millisecond})
	if err != nil {
		t.Fatalf("重试后应成功: %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("status = %d, 期望 200", status)
	}
	if attempts != 3 {
		t.Fatalf("请求次数 = %d, 期望 3", attempts)
	}
}

func TestPostWebhookDoesNotRetryOn4xx(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()

	_, err := postWebhookWith(srv.Client(), srv.URL, monitor.Snapshot{},
		[]time.Duration{time.Millisecond, time.Millisecond})
	if err == nil {
		t.Fatal("4xx 应返回错误，不能当成已发送")
	}
	if attempts != 1 {
		t.Fatalf("请求次数 = %d, 期望 1（4xx 不重试）", attempts)
	}
}

func TestPostWebhookRetriesOn429(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	status, err := postWebhookWith(srv.Client(), srv.URL, monitor.Snapshot{},
		[]time.Duration{time.Millisecond})
	if err != nil || status != http.StatusNoContent {
		t.Fatalf("status=%d err=%v", status, err)
	}
	if attempts != 2 {
		t.Fatalf("请求次数 = %d, 期望 2", attempts)
	}
}

func TestPostWebhookRejectsNonHTTPScheme(t *testing.T) {
	if _, err := postWebhookWith(http.DefaultClient, "file:///etc/passwd",
		monitor.Snapshot{}, nil); err == nil {
		t.Fatal("非 http(s) 的 Webhook URL 应被拒绝")
	}
}

func TestIsLoopbackAddr(t *testing.T) {
	cases := []struct {
		addr string
		want bool
		err  bool
	}{
		{"127.0.0.1:9101", true, false},
		{"[::1]:9101", true, false},
		{"localhost:9101", true, false},
		{"0.0.0.0:9101", false, false},
		{":9101", false, false}, // 所有网卡
		{"192.0.2.10:9101", false, false},
		{"not-an-address", false, true},
	}
	for _, tc := range cases {
		got, err := isLoopbackAddr(tc.addr)
		if (err != nil) != tc.err {
			t.Errorf("isLoopbackAddr(%q) err = %v, 期望错误=%v", tc.addr, err, tc.err)
			continue
		}
		if !tc.err && got != tc.want {
			t.Errorf("isLoopbackAddr(%q) = %v, 期望 %v", tc.addr, got, tc.want)
		}
	}
}

// TestResolveToken: binding to anything but loopback must never leave the HTTP
// surface anonymous, because the reports carry device names and IPs.
func TestResolveToken(t *testing.T) {
	var buf strings.Builder
	token, err := resolveToken(&buf, "127.0.0.1:9101", "")
	if err != nil || token != "" {
		t.Fatalf("回环地址不应生成令牌: token=%q err=%v", token, err)
	}
	if buf.Len() != 0 {
		t.Fatalf("回环地址不应打印令牌: %q", buf.String())
	}

	buf.Reset()
	token, err = resolveToken(&buf, "0.0.0.0:9101", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(token) != 48 {
		t.Fatalf("自动生成的令牌长度 = %d, 期望 48 位十六进制", len(token))
	}
	if !strings.Contains(buf.String(), token) {
		t.Fatalf("生成的令牌应打印给运维: %q", buf.String())
	}

	buf.Reset()
	token, err = resolveToken(&buf, "0.0.0.0:9101", "fixed-token")
	if err != nil || token != "fixed-token" {
		t.Fatalf("显式令牌应原样使用: token=%q err=%v", token, err)
	}
	if buf.Len() != 0 {
		t.Fatalf("显式令牌不应额外打印: %q", buf.String())
	}

	if _, err := resolveToken(io.Discard, "bad", ""); err == nil {
		t.Fatal("无效监听地址应报错")
	}
	if _, err := resolveToken(io.Discard, "0.0.0.0:9101", "   "); err == nil {
		t.Fatal("纯空白访问令牌应报错而不是绕过鉴权")
	}
}

func TestWebhookRefusesRedirectAndLinkLocal(t *testing.T) {
	redirectHit := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectHit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()

	status, err := postWebhookCtx(context.Background(), redirector.URL, monitor.Snapshot{})
	if err == nil || status != http.StatusTemporaryRedirect {
		t.Fatalf("redirect should fail with 307, got status=%d err=%v", status, err)
	}
	if redirectHit {
		t.Fatal("webhook followed HTTP redirect")
	}

	if err := validateWebhookURL("http://169.254.169.254/latest/meta-data/"); err == nil {
		t.Fatal("link-local metadata URL should be rejected")
	}
}

func TestNewWebhookClientDefaultsAndUserAgent(t *testing.T) {
	c := newWebhookClient()
	defer c.CloseIdleConnections()

	tr, ok := c.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport type = %T, want *http.Transport", c.Transport)
	}
	if tr.Proxy != nil {
		t.Fatal("webhook transport must disable Proxy env vars for SSRF safety")
	}
	if tr.TLSHandshakeTimeout <= 0 || tr.IdleConnTimeout <= 0 || !tr.ForceAttemptHTTP2 {
		t.Fatalf("cloned defaults missing: tls=%v idle=%v http2=%v",
			tr.TLSHandshakeTimeout, tr.IdleConnTimeout, tr.ForceAttemptHTTP2)
	}

	var gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	if status, err := postWebhookWith(srv.Client(), srv.URL, monitor.Snapshot{}, nil); err != nil || status != http.StatusOK {
		t.Fatalf("status=%d err=%v", status, err)
	}
	if gotUA != webhookUserAgent {
		t.Fatalf("User-Agent = %q, want %q", gotUA, webhookUserAgent)
	}
}

func TestAgentRunReusesWebhookClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	a := quietAgent(monitor.New())
	a.webhook = srv.URL
	a.webhookClient = srv.Client()
	initial := a.webhookClient
	a.scan = func(context.Context) []model.Report { return []model.Report{{DeviceName: "NVR-A"}} }

	if !a.scanOnce(context.Background()) || !a.scanOnce(context.Background()) {
		t.Fatal("scanOnce should return true")
	}
	if a.webhookClient != initial {
		t.Fatal("webhookClient was replaced instead of reused")
	}
	a.close()
}

func TestRetryDelayJitter(t *testing.T) {
	if got := retryDelay(0); got != 0 {
		t.Fatalf("retryDelay(0) = %v, want 0", got)
	}
	base := time.Second
	for i := 0; i < 50; i++ {
		d := retryDelay(base)
		if d < base || d > base+base/4 {
			t.Fatalf("retryDelay(%v) = %v out of [%v, %v]", base, d, base, base+base/4)
		}
	}
}

func TestParseArgsRejectsNonPositiveInterval(t *testing.T) {
	for _, val := range []string{"0s", "-5m"} {
		if _, err := parseArgs([]string{"--interval", val}); err == nil {
			t.Errorf("parseArgs(--interval %s) should fail", val)
		}
	}
}

func TestTokenFromFlagOrEnv(t *testing.T) {
	env := func(k string) string {
		if k == "NVR_AGENT_TOKEN" {
			return "env-secret"
		}
		return ""
	}
	if got := tokenFromFlagOrEnv("", false, env); got != "env-secret" {
		t.Fatalf("got %q, want env-secret", got)
	}
	if got := tokenFromFlagOrEnv("flag-secret", true, env); got != "flag-secret" {
		t.Fatalf("got %q, want flag-secret", got)
	}
	if got := tokenFromFlagOrEnv("   ", true, env); got != "   " {
		t.Fatalf("explicit whitespace flag should be preserved for validation, got %q", got)
	}
	if got := tokenFromFlagOrEnv("", true, env); got != "" {
		t.Fatalf("explicit empty --token should override env, got %q", got)
	}
}

func TestRunDaemonServeErrCancelsScanImmediately(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	started := make(chan struct{})
	cancelled := make(chan struct{})
	serveErr := make(chan error, 1)

	done := make(chan int, 1)
	go func() {
		code := runDaemon(ctx, time.Hour, nil, serveErr, func(scanCtx context.Context) bool {
			close(started)
			<-scanCtx.Done()
			close(cancelled)
			return false
		}, func() int { return 0 }, io.Discard, io.Discard)
		done <- code
	}()

	<-started
	serveErr <- io.ErrUnexpectedEOF

	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("serveErr did not cancel running scan promptly")
	}
	select {
	case code := <-done:
		if code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
	case <-time.After(time.Second):
		t.Fatal("runDaemon did not return promptly after serveErr")
	}
}

func TestRunDaemonWaitsIntervalAfterScanCompletes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	interval := 30 * time.Millisecond
	scanDur := 25 * time.Millisecond
	var end1, start2 time.Time
	calls := 0
	secondStarted := make(chan struct{})

	done := make(chan int, 1)
	go func() {
		code := runDaemon(ctx, interval, nil, make(chan error), func(scanCtx context.Context) bool {
			calls++
			if calls == 1 {
				time.Sleep(scanDur)
				end1 = time.Now()
				return true
			}
			if calls == 2 {
				start2 = time.Now()
				close(secondStarted)
				cancel()
			}
			return true
		}, func() int { return 143 }, io.Discard, io.Discard)
		done <- code
	}()

	select {
	case <-secondStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("second scan never started")
	}
	if gap := start2.Sub(end1); gap < interval-5*time.Millisecond {
		t.Fatalf("gap between scan end and next scan start = %v, want >= %v", gap, interval)
	}
	if code := <-done; code != 143 {
		t.Fatalf("exit code = %d, want 143", code)
	}
}
