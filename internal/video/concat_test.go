package video

import (
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestSafeConcatProducesExactFPSTimestamps(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}

	const fps = 30
	dir := t.TempDir()
	var segments []string
	for i := 0; i < 4; i++ {
		seg := filepath.Join(dir, "ep"+strconv.Itoa(i)+".mp4")
		gen := exec.Command("ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
			"-f", "lavfi", "-i", "color=c=black:s=64x64:r="+strconv.Itoa(fps),
			"-frames:v", "25",
			"-an", "-sn",
			"-c:v", "libx264", "-preset", "ultrafast", "-crf", "30",
			"-pix_fmt", "yuv420p",
			seg,
		)
		if out, err := gen.CombinedOutput(); err != nil {
			t.Fatalf("generate segment %d: %v\n%s", i, err, out)
		}
		segments = append(segments, seg)
	}

	out := filepath.Join(dir, "cat.mp4")
	if err := SafeConcat(context.Background(), nil, segments, out, true, fps); err != nil {
		t.Fatalf("SafeConcat: %v", err)
	}
	if err := ValidateMP4(context.Background(), nil, out, 100, fps); err != nil {
		t.Fatalf("ValidateMP4: %v", err)
	}

	probe := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0",
		"-show_entries", "frame=pts_time,best_effort_timestamp_time,pkt_pts_time",
		"-of", "csv=p=0", out)
	b, err := probe.Output()
	if err != nil {
		t.Fatalf("ffprobe: %v", err)
	}
	var timestamps []float64
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		ts, ok := firstProbeTimestamp(line)
		if !ok {
			t.Fatalf("parse pts %q", line)
		}
		timestamps = append(timestamps, ts)
	}
	if len(timestamps) != 100 {
		t.Fatalf("want 100 frames got %d", len(timestamps))
	}
	const tol = 1e-4
	var maxDiff float64
	for i, ts := range timestamps {
		diff := math.Abs(ts - float64(i)/float64(fps))
		if diff > maxDiff {
			maxDiff = diff
		}
		if diff > tol {
			t.Fatalf("pts drift at frame %d: pts=%v want=%v diff=%v", i, ts, float64(i)/float64(fps), diff)
		}
	}
	t.Logf("max pts drift=%g", maxDiff)

	// Regression: stream-copy concat drifts past LeRobot tolerance after the
	// first segment boundary. Keep this assertion so we never silently revert.
	if maxDiff >= tol {
		t.Fatalf("unexpected drift %g", maxDiff)
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatal(err)
	}
}

func TestSafeConcatSingleFileCopies(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "src.mp4")
	gen := exec.Command("ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "color=c=black:s=64x64:r=30",
		"-frames:v", "5", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", src)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate: %v\n%s", err, out)
	}
	dst := filepath.Join(dir, "dst.mp4")
	if err := SafeConcat(context.Background(), nil, []string{src}, dst, true, 30); err != nil {
		t.Fatalf("SafeConcat: %v", err)
	}
	srcInfo, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	dstInfo, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if srcInfo.Size() != dstInfo.Size() {
		t.Fatalf("single-file concat should copy bytes: src=%d dst=%d", srcInfo.Size(), dstInfo.Size())
	}
}

func TestConcatCopyCFRSegmentsExactFPS(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}

	const (
		fps    = 30
		nSeg   = 3
		nFrame = 20
	)
	dir := t.TempDir()
	segments := make([]string, nSeg)
	counts := make([]int, nSeg)
	for i := 0; i < nSeg; i++ {
		seg := filepath.Join(dir, "ep"+strconv.Itoa(i)+".mp4")
		gen := exec.Command("ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
			"-f", "lavfi", "-i", "color=c=black:s=64x64:r="+strconv.Itoa(fps),
			"-frames:v", strconv.Itoa(nFrame),
			"-an", "-sn",
			"-c:v", "libx264", "-preset", "ultrafast", "-crf", "30",
			"-bf", "0", "-pix_fmt", "yuv420p",
			"-video_track_timescale", strconv.Itoa(fps*512),
			"-movflags", "+faststart",
			seg,
		)
		if out, err := gen.CombinedOutput(); err != nil {
			t.Fatalf("generate segment %d: %v\n%s", i, err, out)
		}
		segments[i] = seg
		counts[i] = nFrame
	}

	out := filepath.Join(dir, "cat.mp4")
	if err := concatCopy(context.Background(), "ffmpeg", segments, counts, out, fps); err != nil {
		t.Fatalf("concatCopy: %v", err)
	}
	if err := ValidateMP4(context.Background(), nil, out, nSeg*nFrame, fps); err != nil {
		t.Fatalf("ValidateMP4 after copy: %v", err)
	}
	assertExactFPSTimestamps(t, out, nSeg*nFrame, fps)
}

func TestCFRConcatArgsUsesConcatDemuxer(t *testing.T) {
	args := cfrConcatArgs("ffmpeg", "/tmp/list.ffconcat", "/tmp/out.mp4", 30)
	if countFlag(args, "-i") != 1 {
		t.Fatalf("want a single -i (concat list), got %v", args)
	}
	if !containsPair(args, "-f", "concat") {
		t.Fatalf("missing -f concat: %v", args)
	}
	if contains(args, "-filter_complex") {
		t.Fatalf("must not use filter_complex concat: %v", args)
	}
	if !containsPair(args, "-vf", "setpts=N/(30*TB)") {
		t.Fatalf("missing setpts: %v", args)
	}
	if !containsPair(args, "-video_track_timescale", "15360") {
		t.Fatalf("missing timescale: %v", args)
	}
	if args[len(args)-1] != "/tmp/out.mp4" {
		t.Fatalf("output should be last: %v", args)
	}
}

func TestConcatCopyArgsUsesSettsExactCFR(t *testing.T) {
	args := concatCopyArgs("/tmp/list.ffconcat", "/tmp/out.mp4", 30)
	if !containsPair(args, "-f", "concat") {
		t.Fatalf("missing -f concat: %v", args)
	}
	if !containsPair(args, "-c:v", "copy") {
		t.Fatalf("missing -c:v copy: %v", args)
	}
	if !containsPair(args, "-bsf:v", "setts=time_base=1/15360:ts=N*512:duration=512") {
		t.Fatalf("missing exact CFR setts bsf: %v", args)
	}
	if !containsPair(args, "-video_track_timescale", "15360") {
		t.Fatalf("missing timescale: %v", args)
	}
}

func TestSafeConcat90SegmentsNoSingleTickSTTSDrift(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}

	const (
		fps    = 30
		nSeg   = 90
		nFrame = 164 // 164/30 = 5.466666...s; triggers microsecond drift without setts
	)
	dir := t.TempDir()
	seg := filepath.Join(dir, "ep_164.mp4")
	gen := exec.Command("ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "color=c=black:s=64x64:r="+strconv.Itoa(fps),
		"-frames:v", strconv.Itoa(nFrame),
		"-an", "-sn",
		"-c:v", "libx264", "-preset", "ultrafast", "-crf", "35",
		"-bf", "0", "-g", "17", "-pix_fmt", "yuv420p",
		"-video_track_timescale", strconv.Itoa(fps*512),
		"-movflags", "+faststart",
		seg,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate segment: %v\n%s", err, out)
	}

	segments := make([]string, nSeg)
	counts := make([]int, nSeg)
	for i := range segments {
		segments[i] = seg
		counts[i] = nFrame
	}

	// Verify ValidateMP4 catches raw concat drift without setts.
	listFile, err := writeConcatList(segments, fps, counts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(listFile) }()
	drifted := filepath.Join(dir, "drifted.mp4")
	rawCmd := exec.Command("ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
		"-f", "concat", "-safe", "0", "-i", listFile,
		"-an", "-sn", "-c:v", "copy",
		"-video_track_timescale", strconv.Itoa(fps*512),
		"-movflags", "+faststart",
		drifted,
	)
	if out, err := rawCmd.CombinedOutput(); err != nil {
		t.Fatalf("raw concat: %v\n%s", err, out)
	}
	if err := ValidateMP4(context.Background(), nil, drifted, nSeg*nFrame, fps); err == nil {
		t.Fatalf("expected ValidateMP4 to reject 1-tick drifted concat MP4")
	}

	// SafeConcat must emit exact uniform 512-tick stts and exact mdhd duration.
	out := filepath.Join(dir, "exact.mp4")
	if err := SafeConcat(context.Background(), nil, segments, out, true, fps); err != nil {
		t.Fatalf("SafeConcat: %v", err)
	}
	if err := ValidateMP4(context.Background(), nil, out, nSeg*nFrame, fps); err != nil {
		t.Fatalf("ValidateMP4: %v", err)
	}
	timing, err := inspectMP4VideoTiming(out)
	if err != nil {
		t.Fatal(err)
	}
	if timing.totalSamples != nSeg*nFrame {
		t.Fatalf("totalSamples=%d want %d", timing.totalSamples, nSeg*nFrame)
	}
	if len(timing.sttsEntries) != 1 || timing.sttsEntries[0].delta != 512 {
		t.Fatalf("stts=%+v want single uniform delta=512", timing.sttsEntries)
	}
	if timing.duration != uint64(nSeg*nFrame*512) {
		t.Fatalf("mdhd duration=%d want %d", timing.duration, nSeg*nFrame*512)
	}
}

func TestSafeConcatBFrameSegmentsFallbackToCFR(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}

	const fps = 30
	dir := t.TempDir()
	segments := make([]string, 2)
	for i := range segments {
		seg := filepath.Join(dir, "bframe_"+strconv.Itoa(i)+".mp4")
		gen := exec.Command("ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
			"-f", "lavfi", "-i", "testsrc2=s=64x64:r="+strconv.Itoa(fps),
			"-frames:v", "15",
			"-an", "-sn",
			"-c:v", "libx264", "-preset", "fast", "-bf", "2", "-pix_fmt", "yuv420p",
			"-video_track_timescale", strconv.Itoa(fps*512),
			seg,
		)
		if out, err := gen.CombinedOutput(); err != nil {
			t.Fatalf("generate b-frame segment %d: %v\n%s", i, err, out)
		}
		if canStreamCopyExactCFR(seg) {
			t.Fatalf("expected b-frame segment %s to be rejected from stream-copy setts", seg)
		}
		segments[i] = seg
	}

	out := filepath.Join(dir, "out.mp4")
	if err := SafeConcat(context.Background(), nil, segments, out, true, fps); err != nil {
		t.Fatalf("SafeConcat b-frame fallback: %v", err)
	}
	if err := ValidateMP4(context.Background(), nil, out, 30, fps); err != nil {
		t.Fatalf("ValidateMP4 after b-frame fallback: %v", err)
	}
	if !canStreamCopyExactCFR(out) {
		t.Fatalf("expected fallback output %s to have no B-frames or edit-list shift", out)
	}
}

func TestWriteConcatListEscapesQuotes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ep's.mp4")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	list, err := writeConcatList([]string{path}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(list) }()
	data, err := os.ReadFile(list)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	if !strings.Contains(got, `'\''`) {
		t.Fatalf("expected escaped quote in %q", got)
	}
	if !strings.HasPrefix(got, "file '") || !strings.HasSuffix(got, "'\n") {
		t.Fatalf("unexpected list format %q", got)
	}
}

func TestWriteConcatListDuration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ep.mp4")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	list, err := writeConcatList([]string{path}, 30, []int{45})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(list) }()
	data, err := os.ReadFile(list)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	if !strings.Contains(got, "duration 1.5\n") {
		t.Fatalf("missing duration in %q", got)
	}
}

func TestSafeConcatManySegmentsExactFPS(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}

	const (
		fps      = 30
		nSeg     = 32
		frames   = 3
		expected = nSeg * frames
	)
	dir := t.TempDir()
	segments := make([]string, nSeg)
	for i := 0; i < nSeg; i++ {
		seg := filepath.Join(dir, "ep"+strconv.Itoa(i)+".mp4")
		gen := exec.Command("ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
			"-f", "lavfi", "-i", "color=c=black:s=64x64:r="+strconv.Itoa(fps),
			"-frames:v", strconv.Itoa(frames),
			"-an", "-sn",
			"-c:v", "libx264", "-preset", "ultrafast", "-crf", "30",
			"-pix_fmt", "yuv420p",
			seg,
		)
		if out, err := gen.CombinedOutput(); err != nil {
			t.Fatalf("generate segment %d: %v\n%s", i, err, out)
		}
		segments[i] = seg
	}

	out := filepath.Join(dir, "cat.mp4")
	if err := SafeConcat(context.Background(), nil, segments, out, true, fps); err != nil {
		t.Fatalf("SafeConcat: %v", err)
	}
	if err := ValidateMP4(context.Background(), nil, out, expected, fps); err != nil {
		t.Fatalf("ValidateMP4: %v", err)
	}
	assertExactFPSTimestamps(t, out, expected, fps)
}

func assertExactFPSTimestamps(t *testing.T, path string, wantFrames, fps int) {
	t.Helper()
	probe := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0",
		"-show_entries", "frame=pts_time,best_effort_timestamp_time,pkt_pts_time",
		"-of", "csv=p=0", path)
	b, err := probe.Output()
	if err != nil {
		t.Fatalf("ffprobe: %v", err)
	}
	const tol = 1e-4
	var timestamps []float64
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		ts, ok := firstProbeTimestamp(line)
		if !ok {
			t.Fatalf("parse pts %q", line)
		}
		timestamps = append(timestamps, ts)
	}
	if len(timestamps) != wantFrames {
		t.Fatalf("want %d frames got %d", wantFrames, len(timestamps))
	}
	for i, ts := range timestamps {
		diff := math.Abs(ts - float64(i)/float64(fps))
		if diff > tol {
			t.Fatalf("pts drift at frame %d: pts=%v want=%v diff=%v", i, ts, float64(i)/float64(fps), diff)
		}
	}
}

func countFlag(args []string, flag string) int {
	n := 0
	for _, a := range args {
		if a == flag {
			n++
		}
	}
	return n
}

func contains(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

func containsPair(args []string, flag, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag && args[i+1] == value {
			return true
		}
	}
	return false
}
