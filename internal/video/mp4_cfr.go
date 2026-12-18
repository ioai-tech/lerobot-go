package video

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
)

const maxMP4MoovBytes = 128 << 20 // 128 MiB guard for moov box reads

type mp4TrackTiming struct {
	timescale     uint64
	duration      uint64
	totalSamples  uint64
	sttsEntries   []sttsEntry
	hasCTTSOffset bool
	hasELSTShift  bool
}

type sttsEntry struct {
	count uint32
	delta uint32
}

// validateExactCFRContainer checks the MP4 video track's moov/mdhd/stts atoms
// to ensure every frame has an exact 1/fps duration (no 1-tick drift such as
// 511/513 at 1/15360 timescale) and exact container duration (so avg_frame_rate
// equals fps/1). Even a 1-tick (-65us) early PTS passes a 1e-4s check while
// causing torchcodec's approximate seek mode to skip a full frame (+1/fps) or
// fail with EOF on the last frame.
func validateExactCFRContainer(path string, expectedFrames, fps int) error {
	if fps <= 0 {
		return nil
	}
	t, err := inspectMP4VideoTiming(path)
	if err != nil {
		return fmt.Errorf("mp4 timing validation failed for %s: %w", path, err)
	}
	if t.timescale == 0 {
		return fmt.Errorf("video %s has zero mdhd timescale", path)
	}
	if t.timescale%uint64(fps) != 0 {
		return fmt.Errorf("video %s timescale=%d is not divisible by fps=%d", path, t.timescale, fps)
	}
	if t.totalSamples == 0 {
		return fmt.Errorf("video %s has zero samples in stts", path)
	}
	if expectedFrames > 0 && t.totalSamples != uint64(expectedFrames) {
		return fmt.Errorf("video frame count mismatch for %s: stts=%d expected=%d", path, t.totalSamples, expectedFrames)
	}
	wantDelta := t.timescale / uint64(fps)
	var frameIdx uint64
	for _, e := range t.sttsEntries {
		if e.count == 0 {
			continue
		}
		if uint64(e.delta) != wantDelta {
			return fmt.Errorf(
				"video %s non-uniform stts delta at frame %d: got %d ticks, want %d (timescale=%d fps=%d)",
				path, frameIdx, e.delta, wantDelta, t.timescale, fps,
			)
		}
		frameIdx += uint64(e.count)
	}
	wantDuration := t.totalSamples * wantDelta
	if t.duration != wantDuration {
		return fmt.Errorf(
			"video %s mdhd duration mismatch: got %d want %d (frames=%d timescale=%d fps=%d)",
			path, t.duration, wantDuration, t.totalSamples, t.timescale, fps,
		)
	}
	return nil
}

// canStreamCopyExactCFR reports whether path can be stream-copied through
// setts=ts=N*512 without reordering display timestamps (requires no B-frame
// composition offsets and no edit-list start shift).
func canStreamCopyExactCFR(path string) bool {
	t, err := inspectMP4VideoTiming(path)
	if err != nil {
		return false
	}
	return t.totalSamples > 0 && !t.hasCTTSOffset && !t.hasELSTShift
}

func inspectMP4VideoTiming(path string) (mp4TrackTiming, error) {
	moov, err := readMP4MoovBox(path)
	if err != nil {
		return mp4TrackTiming{}, err
	}
	var found bool
	var timing mp4TrackTiming
	err = walkMP4Boxes(moov, func(boxType string, payload []byte) error {
		if boxType != "trak" || found {
			return nil
		}
		t, isVideo, parseErr := parseMP4TrakTiming(payload)
		if parseErr != nil {
			return parseErr
		}
		if isVideo {
			timing = t
			found = true
		}
		return nil
	})
	if err != nil {
		return mp4TrackTiming{}, err
	}
	if !found {
		return mp4TrackTiming{}, fmt.Errorf("no video track found in moov")
	}
	return timing, nil
}

func readMP4MoovBox(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	fileSize := st.Size()
	var pos int64
	var hdr [16]byte
	for pos+8 <= fileSize {
		if _, err := f.Seek(pos, io.SeekStart); err != nil {
			return nil, err
		}
		if _, err := io.ReadFull(f, hdr[:8]); err != nil {
			return nil, err
		}
		size := int64(binary.BigEndian.Uint32(hdr[0:4]))
		boxType := string(hdr[4:8])
		hdrLen := int64(8)
		if size == 1 {
			if pos+16 > fileSize {
				return nil, fmt.Errorf("truncated extended mp4 box %q", boxType)
			}
			if _, err := io.ReadFull(f, hdr[8:16]); err != nil {
				return nil, err
			}
			size = int64(binary.BigEndian.Uint64(hdr[8:16]))
			hdrLen = 16
		} else if size == 0 {
			size = fileSize - pos
		}
		if size < hdrLen || pos+size > fileSize {
			return nil, fmt.Errorf("invalid mp4 box %q size=%d at offset=%d", boxType, size, pos)
		}
		if boxType == "moov" {
			payloadSize := size - hdrLen
			if payloadSize > maxMP4MoovBytes {
				return nil, fmt.Errorf("moov box too large (%d bytes)", payloadSize)
			}
			buf := make([]byte, payloadSize)
			if _, err := io.ReadFull(f, buf); err != nil {
				return nil, err
			}
			return buf, nil
		}
		pos += size
	}
	return nil, fmt.Errorf("moov box not found")
}

func walkMP4Boxes(data []byte, fn func(boxType string, payload []byte) error) error {
	pos := 0
	for pos+8 <= len(data) {
		size := int(binary.BigEndian.Uint32(data[pos : pos+4]))
		boxType := string(data[pos+4 : pos+8])
		hdrLen := 8
		if size == 1 {
			if pos+16 > len(data) {
				return fmt.Errorf("truncated extended box %q", boxType)
			}
			ext := binary.BigEndian.Uint64(data[pos+8 : pos+16])
			if ext > uint64(len(data)-pos) {
				return fmt.Errorf("invalid extended box %q size=%d", boxType, ext)
			}
			size = int(ext)
			hdrLen = 16
		} else if size == 0 {
			size = len(data) - pos
		}
		if size < hdrLen || pos+size > len(data) {
			return fmt.Errorf("invalid box %q size=%d", boxType, size)
		}
		if err := fn(boxType, data[pos+hdrLen:pos+size]); err != nil {
			return err
		}
		pos += size
	}
	return nil
}

func parseMP4TrakTiming(trak []byte) (mp4TrackTiming, bool, error) {
	var t mp4TrackTiming
	var isVideo bool
	var elstPayload []byte

	err := walkMP4Boxes(trak, func(boxType string, payload []byte) error {
		switch boxType {
		case "edts":
			return walkMP4Boxes(payload, func(bt string, p []byte) error {
				if bt == "elst" {
					elstPayload = p
				}
				return nil
			})
		case "mdia":
			return walkMP4Boxes(payload, func(bt string, p []byte) error {
				switch bt {
				case "hdlr":
					if len(p) >= 12 && string(p[8:12]) == "vide" {
						isVideo = true
					}
				case "mdhd":
					ts, dur, parseErr := parseMP4MDHD(p)
					if parseErr != nil {
						return parseErr
					}
					t.timescale = ts
					t.duration = dur
				case "minf":
					return walkMP4Boxes(p, func(mbt string, mp []byte) error {
						if mbt != "stbl" {
							return nil
						}
						return walkMP4Boxes(mp, func(sbt string, sp []byte) error {
							switch sbt {
							case "stts":
								entries, total, parseErr := parseMP4STTS(sp)
								if parseErr != nil {
									return parseErr
								}
								t.sttsEntries = entries
								t.totalSamples = total
							case "ctts":
								hasOffset, parseErr := parseMP4CTTSHasNonZero(sp)
								if parseErr != nil {
									return parseErr
								}
								t.hasCTTSOffset = hasOffset
							}
							return nil
						})
					})
				}
				return nil
			})
		}
		return nil
	})
	if err != nil {
		return mp4TrackTiming{}, false, err
	}
	if !isVideo {
		return mp4TrackTiming{}, false, nil
	}
	if len(elstPayload) > 0 {
		hasShift, err := parseMP4ELSTHasShift(elstPayload)
		if err != nil {
			return mp4TrackTiming{}, false, err
		}
		t.hasELSTShift = hasShift
	}
	return t, true, nil
}

func parseMP4MDHD(p []byte) (timescale, duration uint64, err error) {
	if len(p) < 20 {
		return 0, 0, fmt.Errorf("mdhd too short (%d bytes)", len(p))
	}
	switch p[0] {
	case 0:
		timescale = uint64(binary.BigEndian.Uint32(p[12:16]))
		duration = uint64(binary.BigEndian.Uint32(p[16:20]))
	case 1:
		if len(p) < 32 {
			return 0, 0, fmt.Errorf("mdhd v1 too short (%d bytes)", len(p))
		}
		timescale = uint64(binary.BigEndian.Uint32(p[20:24]))
		duration = binary.BigEndian.Uint64(p[24:32])
	default:
		return 0, 0, fmt.Errorf("unsupported mdhd version %d", p[0])
	}
	return timescale, duration, nil
}

func parseMP4STTS(p []byte) ([]sttsEntry, uint64, error) {
	if len(p) < 8 {
		return nil, 0, fmt.Errorf("stts too short (%d bytes)", len(p))
	}
	count := int(binary.BigEndian.Uint32(p[4:8]))
	if 8+count*8 > len(p) {
		return nil, 0, fmt.Errorf("stts truncated: entries=%d len=%d", count, len(p))
	}
	entries := make([]sttsEntry, count)
	var total uint64
	for i := 0; i < count; i++ {
		off := 8 + i*8
		c := binary.BigEndian.Uint32(p[off : off+4])
		d := binary.BigEndian.Uint32(p[off+4 : off+8])
		entries[i] = sttsEntry{count: c, delta: d}
		total += uint64(c)
	}
	return entries, total, nil
}

func parseMP4CTTSHasNonZero(p []byte) (bool, error) {
	if len(p) < 8 {
		return false, fmt.Errorf("ctts too short (%d bytes)", len(p))
	}
	count := int(binary.BigEndian.Uint32(p[4:8]))
	if 8+count*8 > len(p) {
		return false, fmt.Errorf("ctts truncated: entries=%d len=%d", count, len(p))
	}
	for i := 0; i < count; i++ {
		off := 8 + i*8
		sampleCount := binary.BigEndian.Uint32(p[off : off+4])
		sampleOffset := binary.BigEndian.Uint32(p[off+4 : off+8])
		if sampleCount > 0 && sampleOffset != 0 {
			return true, nil
		}
	}
	return false, nil
}

func parseMP4ELSTHasShift(p []byte) (bool, error) {
	if len(p) < 8 {
		return false, fmt.Errorf("elst too short (%d bytes)", len(p))
	}
	ver := p[0]
	count := int(binary.BigEndian.Uint32(p[4:8]))
	entrySize := 12
	if ver == 1 {
		entrySize = 20
	} else if ver != 0 {
		return false, fmt.Errorf("unsupported elst version %d", ver)
	}
	if 8+count*entrySize > len(p) {
		return false, fmt.Errorf("elst truncated: entries=%d len=%d", count, len(p))
	}
	for i := 0; i < count; i++ {
		off := 8 + i*entrySize
		var mediaTime int64
		if ver == 0 {
			mediaTime = int64(int32(binary.BigEndian.Uint32(p[off+4 : off+8])))
		} else {
			mediaTime = int64(binary.BigEndian.Uint64(p[off+8 : off+16]))
		}
		if mediaTime != 0 {
			return true, nil
		}
	}
	return false, nil
}
