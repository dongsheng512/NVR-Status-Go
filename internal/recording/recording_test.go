package recording

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"nvrstatus/internal/model"
	"nvrstatus/internal/util"
	"nvrstatus/internal/xmlnode"
)

type fakeFetcher struct {
	get     map[string]string
	post    map[string]string
	cameras []model.Camera
	loc     *time.Location
}

func (f *fakeFetcher) Get(endpoint string) (string, error) { return f.get[endpoint], nil }
func (f *fakeFetcher) Post(endpoint, body string) (string, error) {
	return f.post[endpoint], nil
}
func (f *fakeFetcher) DeviceLocation() *time.Location   { return f.loc }
func (f *fakeFetcher) Cameras() ([]model.Camera, error) { return f.cameras, nil }
func (f *fakeFetcher) Context() context.Context         { return context.Background() }

func TestPhysicalChannel(t *testing.T) {
	cases := []struct{ xml, want string }{
		{`<Track><id>101</id><Channel>101</Channel></Track>`, "1"},
		{`<Track><id>102</id><Channel>102</Channel></Track>`, "1"},
		{`<Track><id>6401</id><Channel>6401</Channel></Track>`, "64"},
		{`<Track><id>6402</id><Channel>6402</Channel></Track>`, "64"},
		{`<Track><id>100</id><Channel>100</Channel></Track>`, "100"},
		{`<Track><id>abc</id><Channel>abc</Channel></Track>`, "abc"},
		{`<Track><id>9</id><Channel>9</Channel><SrcChannel>3</SrcChannel></Track>`, "3"},
	}
	for _, c := range cases {
		root, err := xmlnode.Parse(c.xml)
		if err != nil {
			t.Fatal(err)
		}
		if got := PhysicalChannel(root); got != c.want {
			t.Errorf("%s: got %s want %s", c.xml, got, c.want)
		}
	}
}

func TestSaveAudio(t *testing.T) {
	root, _ := xmlnode.Parse(`<Track><CustomExtension><SaveAudio>true</SaveAudio></CustomExtension></Track>`)
	if got := SaveAudio(root); got == nil || !*got {
		t.Fatalf("want true, got %v", got)
	}
	root2, _ := xmlnode.Parse(`<Track><CustomExtension><SaveAudio>false</SaveAudio></CustomExtension></Track>`)
	if got := SaveAudio(root2); got == nil || *got {
		t.Fatalf("want false, got %v", got)
	}
	root3, _ := xmlnode.Parse(`<Track/>`)
	if got := SaveAudio(root3); got != nil {
		t.Fatalf("want nil, got %v", *got)
	}
}

const tracksXML = `<TrackList>
 <Track>
  <id>102</id><Channel>102</Channel>
  <Actions><Record>true</Record><ActionRecordingMode>MDR</ActionRecordingMode></Actions>
 </Track>
 <Track>
  <id>101</id><Channel>101</Channel>
  <Actions><Record>true</Record><ActionRecordingMode>CMR</ActionRecordingMode></Actions>
  <CustomExtension><SaveAudio>true</SaveAudio></CustomExtension>
 </Track>
 <Track>
  <id>201</id><Channel>201</Channel>
  <Actions><Record>false</Record></Actions>
 </Track>
</TrackList>`

func TestRecordingStatusMergesStreams(t *testing.T) {
	f := &fakeFetcher{
		get: map[string]string{"/ContentMgmt/record/tracks": tracksXML},
		cameras: []model.Camera{
			{ID: "1", Name: "前门", Online: "true"},
			{ID: "2", Name: "后门", Online: "false"},
		},
		loc: time.UTC,
	}
	s := &Service{F: f, LookbackMinutes: 60, SearchWorkers: 2, CheckDiskRecording: false,
		BusyStartHour: 10, BusyEndHour: 18, Now: func() time.Time { return time.Date(2026, 9, 11, 12, 0, 0, 0, time.Local) }}
	records, err := s.RecordingStatus()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("records = %d, want 2 (main/sub merged)", len(records))
	}
	if records[0].Channel != "1" || records[0].TrackID != "101" {
		t.Fatalf("first = %+v", records[0])
	}
	if records[0].Name != "前门" || records[0].RecordingMode != "连续录像" || records[0].RecordingSchedule != "1/1" {
		t.Fatalf("first fields = %+v", records[0])
	}
	if records[0].HasAudio == nil || !*records[0].HasAudio {
		t.Fatalf("hasAudio = %v", records[0].HasAudio)
	}
	if records[0].DiskStatus != model.StatusSkip || records[0].DiskDetail != "已跳过近期录像检查" {
		t.Fatalf("disk = %s/%s", records[0].DiskStatus, records[0].DiskDetail)
	}
	if records[1].Channel != "2" || records[1].RecordingOK != "未配置" {
		t.Fatalf("second = %+v", records[1])
	}
}

const searchXML = `<CMSearchResult>
 <totalMatches>1</totalMatches>
 <searchMatchItem>
  <timeSpan><startTime>2026-09-11T03:00:00Z</startTime><endTime>2026-09-11T03:30:00Z</endTime></timeSpan>
  <mediaSegmentDescriptor><playbackURI>rtsp://192.0.2.10:554/Streaming/tracks/101?starttime=20260911T030000Z&amp;endtime=20260911T033000Z</playbackURI></mediaSegmentDescriptor>
 </searchMatchItem>
</CMSearchResult>`

func TestSearchTrackRecent(t *testing.T) {
	now := time.Date(2026, 9, 11, 3, 35, 0, 0, time.UTC)
	f := &fakeFetcher{
		post: map[string]string{"/ContentMgmt/search": searchXML},
		loc:  time.UTC,
	}
	s := &Service{F: f, LookbackMinutes: 60, SearchWorkers: 1, Now: func() time.Time { return now }}
	res := s.SearchTrackRecent("101")
	if !res.OK || res.Status != model.StatusOK {
		t.Fatalf("res = %+v", res)
	}
	if res.Segments != 1 || res.PlaybackURI == "" || !strings.Contains(res.Detail, "近期有录像") {
		t.Fatalf("res = %+v", res)
	}
	if res.LatestEnd == nil || !res.LatestEnd.Equal(time.Date(2026, 9, 11, 3, 30, 0, 0, time.UTC)) {
		t.Fatalf("latest = %v", res.LatestEnd)
	}
}

func TestSearchTrackRecentNoMatches(t *testing.T) {
	f := &fakeFetcher{post: map[string]string{"/ContentMgmt/search": `<CMSearchResult><totalMatches>0</totalMatches></CMSearchResult>`}, loc: time.UTC}
	s := &Service{F: f, LookbackMinutes: 60, Now: func() time.Time { return time.Date(2026, 9, 11, 3, 35, 0, 0, time.UTC) }}
	res := s.SearchTrackRecent("101")
	if res.Status != model.StatusBad || !strings.Contains(res.Detail, "无录像片段") {
		t.Fatalf("res = %+v", res)
	}
}

func TestBusyWindowAndPick(t *testing.T) {
	now := time.Date(2026, 9, 11, 12, 0, 0, 0, time.Local)
	s := &Service{BusyStartHour: 10, BusyEndHour: 18, Now: func() time.Time { return now }}
	ws, we, label := s.BusyHoursWindow()
	if ws.Local().Format("15:04") != "10:00" {
		t.Fatalf("ws = %v label=%s", ws, label)
	}
	if we.Local().Format("15:04") != "11:50" {
		t.Fatalf("we = %v", we)
	}
	clipS, clipE, _ := s.PickBusyClipTimes(6, nil)
	if clipS.Before(ws) || clipE.After(we) || clipE.Sub(clipS) != 6*time.Second {
		t.Fatalf("clip %v..%v outside %v..%v", clipS, clipE, ws, we)
	}
}

// The preferred hours used to be cosmetic: a hard-coded 14:00 anchor meant
// 9-18 and 10-20 produced the exact same probe instant. The probe point is now
// random within the window; deterministic RandInt64N keeps this test stable.
func TestPickBusyClipTimesFollowsPreferredHours(t *testing.T) {
	now := time.Date(2026, 11, 5, 17, 20, 0, 0, time.Local)
	seen := map[string]bool{}
	for _, tc := range []struct{ sh, eh int }{
		{9, 18}, {10, 20}, {11, 13}, {0, 10},
	} {
		s := &Service{BusyStartHour: tc.sh, BusyEndHour: tc.eh, Now: func() time.Time { return now },
			RandInt64N: func(n int64) int64 { return n / 2 }}
		ws, we, _ := s.BusyHoursWindow()
		cs, ce, label := s.PickBusyClipTimes(6, nil)
		if cs.Before(ws) || ce.After(we) {
			t.Fatalf("%d-%d: clip %v..%v outside window %v..%v", tc.sh, tc.eh, cs, ce, ws, we)
		}
		if ce.Sub(cs) != 6*time.Second {
			t.Fatalf("%d-%d: duration = %v", tc.sh, tc.eh, ce.Sub(cs))
		}
		if got := cs.Local().Format("15:04"); got == "14:00" {
			t.Fatalf("%d-%d: still pinned to the hard-coded 14:00 peak", tc.sh, tc.eh)
		}
		key := cs.Format("15:04:05")
		if seen[key] {
			t.Fatalf("%d-%d produced the same probe instant %s as an earlier window", tc.sh, tc.eh, key)
		}
		seen[key] = true
		if !strings.Contains(label, "优先时段随机点") {
			t.Fatalf("%d-%d: label = %q", tc.sh, tc.eh, label)
		}
	}
}

func TestPickBusyClipTimesRandomizesWithinWindow(t *testing.T) {
	now := time.Date(2026, 11, 5, 17, 20, 0, 0, time.Local)
	ws, we, _ := (&Service{BusyStartHour: 9, BusyEndHour: 18, Now: func() time.Time { return now }}).BusyHoursWindow()
	for _, pick := range []func(int64) int64{
		func(n int64) int64 { return 0 },     // earliest legal start
		func(n int64) int64 { return n - 1 }, // latest legal start
	} {
		s := &Service{BusyStartHour: 9, BusyEndHour: 18, Now: func() time.Time { return now }, RandInt64N: pick}
		cs, ce, label := s.PickBusyClipTimes(6, nil)
		if cs.Before(ws) || ce.After(we) || ce.Sub(cs) != 6*time.Second {
			t.Fatalf("random clip %v..%v outside %v..%v", cs, ce, ws, we)
		}
		if !strings.Contains(label, "优先时段随机点") {
			t.Fatalf("label = %q", label)
		}
	}
}

func TestPickBusyClipTimesFixedInstant(t *testing.T) {
	now := time.Date(2026, 9, 11, 12, 0, 0, 0, time.Local)
	at := time.Date(2026, 9, 11, 9, 5, 0, 0, time.Local)
	s := &Service{BusyStartHour: 10, BusyEndHour: 18, Now: func() time.Time { return now }}
	clipS, clipE, label := s.PickBusyClipTimes(6, &at)
	if !clipS.Equal(at) && !clipS.Equal(at.Add(-6*time.Second)) {
		t.Fatalf("clipS = %v", clipS)
	}
	if clipE.Sub(clipS) != 6*time.Second {
		t.Fatalf("duration %v", clipE.Sub(clipS))
	}
	if !strings.Contains(label, "定点抽检 09-11 09:05:00") || !strings.Contains(label, "抽检点") {
		t.Fatalf("label = %s", label)
	}
}

func TestJudgeRecordingOK(t *testing.T) {
	yes := true
	no := false
	cases := []struct {
		rec  model.Record
		want string
	}{
		{model.Record{RecordingEnabled: &no}, "未配置"},
		{model.Record{RecordingEnabled: &yes, DiskStatus: model.StatusSkip}, "跳过"},
		{model.Record{RecordingEnabled: &yes, DiskStatus: model.StatusBad}, "异常"},
		{model.Record{RecordingEnabled: &yes, DiskStatus: model.StatusUnknown}, "未知"},
		{model.Record{RecordingEnabled: &yes, DiskStatus: model.StatusOK}, "正常"},
		{model.Record{RecordingEnabled: &yes, DiskStatus: model.StatusOK, VideoProbe: model.StatusBad}, "异常"},
	}
	for _, c := range cases {
		if got := judgeRecordingOK(&c.rec); got != c.want {
			t.Errorf("rec=%+v got %s want %s", c.rec, got, c.want)
		}
	}
}

func TestRecordingStatusKeepsSkipForUnconfiguredChannel(t *testing.T) {
	tracksXML := `<TrackList>
  <Track>
    <id>101</id>
    <Channel>101</Channel>
    <SrcChannel>1</SrcChannel>
    <Schedule><enabled>false</enabled></Schedule>
  </Track>
</TrackList>`
	f := &fakeFetcher{
		get: map[string]string{"/ContentMgmt/record/tracks": tracksXML},
		loc: time.UTC,
	}
	s := &Service{
		F:                  f,
		LookbackMinutes:    60,
		CheckDiskRecording: true,
		SearchWorkers:      2,
	}
	recs, err := s.RecordingStatus()
	if err != nil {
		t.Fatalf("RecordingStatus: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("len(recs) = %d, want 1", len(recs))
	}
	if recs[0].DiskStatus != model.StatusSkip {
		t.Fatalf("DiskStatus = %q, want %q (detail=%q)", recs[0].DiskStatus, model.StatusSkip, recs[0].DiskDetail)
	}
	if recs[0].DiskDetail != "未配置录像计划" {
		t.Fatalf("DiskDetail = %q, want 未配置录像计划", recs[0].DiskDetail)
	}
}

func TestSaveAudioDeeplyNested(t *testing.T) {
	const depth = 20000
	var b strings.Builder
	b.WriteString(strings.Repeat("<a>", depth))
	b.WriteString("<SaveAudio>true</SaveAudio>")
	b.WriteString(strings.Repeat("</a>", depth))
	root, err := xmlnode.Parse(b.String())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	got := SaveAudio(root)
	if got == nil || !*got {
		t.Fatalf("SaveAudio = %v, want true", got)
	}
}

func TestSearchTrackRecentResponseStatusIsUnknown(t *testing.T) {
	f := &fakeFetcher{
		post: map[string]string{
			"/ContentMgmt/search": `<ResponseStatus><statusCode>6</statusCode><statusString>Invalid Content</statusString></ResponseStatus>`,
		},
		loc: time.UTC,
	}
	s := &Service{F: f, LookbackMinutes: 60}
	res := s.SearchTrackRecent("101")
	if res.Status != model.StatusUnknown {
		t.Fatalf("Status = %q, want %q (detail=%q)", res.Status, model.StatusUnknown, res.Detail)
	}
}

type pagedFetcher struct {
	pages []string
	idx   int
}

func (p *pagedFetcher) Get(endpoint string) (string, error) { return "", nil }
func (p *pagedFetcher) Post(endpoint, body string) (string, error) {
	if p.idx >= len(p.pages) {
		return `<CMSearchResult><responseStatusStrg>NO MATCHES</responseStatusStrg></CMSearchResult>`, nil
	}
	out := p.pages[p.idx]
	p.idx++
	return out, nil
}
func (p *pagedFetcher) DeviceLocation() *time.Location   { return time.UTC }
func (p *pagedFetcher) Cameras() ([]model.Camera, error) { return nil, nil }
func (p *pagedFetcher) Context() context.Context         { return context.Background() }

func TestSearchTrackRecentPagesForwardOnMORE(t *testing.T) {
	pf := &pagedFetcher{
		pages: []string{
			`<CMSearchResult><responseStatusStrg>MORE</responseStatusStrg><searchMatchItem><timeSpan><startTime>2026-09-11T03:00:00Z</startTime><endTime>2026-09-11T03:10:00Z</endTime></timeSpan></searchMatchItem></CMSearchResult>`,
			`<CMSearchResult><responseStatusStrg>OK</responseStatusStrg><searchMatchItem><timeSpan><startTime>2026-09-11T03:20:00Z</startTime><endTime>2026-09-11T03:30:00Z</endTime></timeSpan></searchMatchItem></CMSearchResult>`,
		},
	}
	s := &Service{F: pf, LookbackMinutes: 60}
	matches, err := s.cmsearchCollect("101", time.Date(2026, 9, 11, 2, 30, 0, 0, time.UTC), time.Date(2026, 9, 11, 3, 35, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("cmsearchCollect: %v", err)
	}
	if len(matches) != 2 {
		t.Fatalf("len(matches) = %d, want 2", len(matches))
	}
	if got := matches[1].FindText(".//endTime", ""); got != "2026-09-11T03:30:00Z" {
		t.Fatalf("second match endTime = %q, want 2026-09-11T03:30:00Z", got)
	}
}

func TestJudgeRecordingOKChecksAudioProbeBad(t *testing.T) {
	yes := true
	r := model.Record{
		RecordingEnabled: &yes,
		DiskStatus:       model.StatusOK,
		VideoProbe:       model.StatusOK,
		AudioProbe:       model.StatusBad,
	}
	if got := JudgeRecordingOK(&r); got != model.StatusBad {
		t.Fatalf("JudgeRecordingOK = %q, want %q", got, model.StatusBad)
	}
}

type cancelOnPostFetcher struct {
	fakeFetcher
	ctx    context.Context
	cancel context.CancelFunc
}

func (f *cancelOnPostFetcher) Context() context.Context { return f.ctx }
func (f *cancelOnPostFetcher) Post(endpoint, body string) (string, error) {
	f.cancel()
	return "", util.ErrCancelled
}

func TestRecordingStatusPropagatesCancelOnLastTrack(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := &cancelOnPostFetcher{
		fakeFetcher: fakeFetcher{
			get: map[string]string{
				"/ContentMgmt/record/tracks": `<TrackList><Track><id>101</id><Channel>101</Channel><Actions><Record>true</Record></Actions></Track></TrackList>`,
			},
			cameras: []model.Camera{{ID: "1", Name: "前门", Online: "true"}},
		},
		ctx:    ctx,
		cancel: cancel,
	}
	s := &Service{
		F:                  f,
		LookbackMinutes:    60,
		SearchWorkers:      2,
		CheckDiskRecording: true,
	}
	_, err := s.RecordingStatus()
	if !errors.Is(err, util.ErrCancelled) {
		t.Fatalf("RecordingStatus err = %v, want util.ErrCancelled", err)
	}
}

type errSearchFetcher struct {
	fakeFetcher
	searchErr error
}

func (f *errSearchFetcher) Post(endpoint, body string) (string, error) {
	return "", f.searchErr
}

func TestMergePhysicalPrefersEnabledAndPreservesAudio(t *testing.T) {
	f, tr := false, true
	recs := []model.Record{
		{Channel: "1", TrackID: "101", RecordingEnabled: &f, HasAudio: &tr},
		{Channel: "1", TrackID: "102", RecordingEnabled: &tr, HasAudio: nil},
	}
	out, merged := mergePhysical(recs)
	if merged != 1 || len(out) != 1 {
		t.Fatalf("merged=%d len=%d, want 1/1", merged, len(out))
	}
	if out[0].TrackID != "102" {
		t.Fatalf("kept TrackID=%s, want enabled 102", out[0].TrackID)
	}
	if out[0].HasAudio == nil || !*out[0].HasAudio {
		t.Fatalf("HasAudio was not preserved from sibling track: %+v", out[0].HasAudio)
	}
}

func TestSearchTrackInRangePropagatesNonCancelError(t *testing.T) {
	boom := errors.New("boom")
	s := &Service{F: &errSearchFetcher{searchErr: boom}}
	now := time.Now()
	res := s.SearchTrackInRange("101", now.Add(-time.Minute), now)
	if !errors.Is(res.Err, boom) || res.Detail != "检索失败" {
		t.Fatalf("SearchTrackInRange = %+v, want Err=boom Detail=检索失败", res)
	}
}

func TestCMSSearchEscapesTrackIDAndCaseInsensitiveRecord(t *testing.T) {
	var seenBody string
	f := &capturePostFetcher{
		get: map[string]string{
			"/ContentMgmt/record/tracks": `<TrackList><Track><id>101</id><Channel>101</Channel><Actions><Record>TRUE</Record></Actions></Track></TrackList>`,
		},
		onPost: func(_, body string) (string, error) {
			seenBody = body
			return `<CMSearchResult><totalMatches>0</totalMatches></CMSearchResult>`, nil
		},
	}
	s := &Service{F: f, LookbackMinutes: 60}
	recs, err := s.RecordingStatus()
	if err != nil || len(recs) != 1 {
		t.Fatalf("RecordingStatus = (%d, %v)", len(recs), err)
	}
	if recs[0].RecordingEnabled == nil || !*recs[0].RecordingEnabled {
		t.Fatalf("case-insensitive <Record>TRUE</Record> should enable recording")
	}
	_, _, _, _, _ = s.cmsearchPage("101<x>&y", time.Now().Add(-time.Minute), time.Now(), 40, 0)
	if !strings.Contains(seenBody, "<trackID>101&lt;x&gt;&amp;y</trackID>") {
		t.Fatalf("trackID was not XML-escaped in body: %s", seenBody)
	}
}

type capturePostFetcher struct {
	get    map[string]string
	onPost func(endpoint, body string) (string, error)
}

func (c *capturePostFetcher) Get(ep string) (string, error)        { return c.get[ep], nil }
func (c *capturePostFetcher) Post(ep, body string) (string, error) { return c.onPost(ep, body) }
func (c *capturePostFetcher) DeviceLocation() *time.Location       { return time.UTC }
func (c *capturePostFetcher) Cameras() ([]model.Camera, error)     { return nil, nil }
func (c *capturePostFetcher) Context() context.Context             { return context.Background() }
