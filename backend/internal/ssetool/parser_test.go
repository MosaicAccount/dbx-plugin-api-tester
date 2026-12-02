package ssetool

import (
	"io"
	"strings"
	"testing"
)

func collect(t *testing.T, stream string) []*Frame {
	t.Helper()
	parser := NewParser(strings.NewReader(stream))
	frames := make([]*Frame, 0, 4)
	for {
		frame, err := parser.Next()
		if err == io.EOF {
			return frames
		}
		if err != nil {
			t.Fatalf("Next failed: %v", err)
		}
		frames = append(frames, frame)
	}
}

func TestParseBasicEvent(t *testing.T) {
	frames := collect(t, "data: hello\n\n")
	if len(frames) != 1 {
		t.Fatalf("expected 1 frame, got %d", len(frames))
	}
	frame := frames[0]
	if frame.Kind != FrameEvent || frame.Type != "message" || frame.Data != "hello" {
		t.Fatalf("unexpected frame %#v", frame)
	}
	if frame.Retry != -1 {
		t.Fatalf("retry should be -1 when absent, got %d", frame.Retry)
	}
}

func TestParseMultiLineData(t *testing.T) {
	frames := collect(t, "data: first\ndata: second\n\n")
	if len(frames) != 1 || frames[0].Data != "first\nsecond" {
		t.Fatalf("unexpected frames %#v", frames)
	}
}

func TestParseEventFields(t *testing.T) {
	frames := collect(t, "event: delta\nid: 42\nretry: 5000\ndata: x\n\n")
	if len(frames) != 1 {
		t.Fatalf("expected 1 frame, got %d", len(frames))
	}
	frame := frames[0]
	if frame.Type != "delta" || frame.ID != "42" || frame.Retry != 5000 || frame.Data != "x" {
		t.Fatalf("unexpected frame %#v", frame)
	}
}

// 心跳是注释行；它不能打断正在累积的事件块。
func TestParseCommentKeepsBlock(t *testing.T) {
	frames := collect(t, "data: a\n: ping\ndata: b\n\n")
	if len(frames) != 2 {
		t.Fatalf("expected 2 frames, got %d", len(frames))
	}
	if frames[0].Kind != FrameComment || frames[0].Data != "ping" {
		t.Fatalf("unexpected comment %#v", frames[0])
	}
	if frames[1].Kind != FrameEvent || frames[1].Data != "a\nb" {
		t.Fatalf("comment must not drop accumulated data: %#v", frames[1])
	}
}

func TestParseLineEndings(t *testing.T) {
	for name, stream := range map[string]string{
		"lf":   "data: a\n\n",
		"crlf": "data: a\r\n\r\n",
		"cr":   "data: a\r\r",
	} {
		frames := collect(t, stream)
		if len(frames) != 1 || frames[0].Data != "a" {
			t.Fatalf("%s: unexpected frames %#v", name, frames)
		}
	}
}

func TestParseSkipsBlocksWithoutData(t *testing.T) {
	frames := collect(t, "event: ignored\n\n")
	if len(frames) != 0 {
		t.Fatalf("block without data must not dispatch: %#v", frames)
	}
}

func TestParseUnknownFieldAndLeadingSpace(t *testing.T) {
	frames := collect(t, "comment: ignored\ndata:  two spaces\n\n")
	if len(frames) != 1 || frames[0].Data != " two spaces" {
		t.Fatalf("unexpected frames %#v", frames)
	}
}

// id 在块之间保持：服务端只在第一条事件写 id 时，后续事件仍要能显示它。
func TestParseIDPersistsAndRejectsNUL(t *testing.T) {
	frames := collect(t, "id: 7\ndata: a\n\ndata: b\n\nid: a\x00b\ndata: c\n\n")
	if len(frames) != 3 {
		t.Fatalf("expected 3 frames, got %d", len(frames))
	}
	if frames[0].ID != "7" || frames[1].ID != "7" {
		t.Fatalf("id must persist across blocks: %#v", frames)
	}
	if frames[2].ID != "7" {
		t.Fatalf("id with NUL must be ignored: %#v", frames[2])
	}
}

func TestParseRetryClampAndInvalid(t *testing.T) {
	frames := collect(t, "retry: 5\ndata: a\n\nretry: 120000\ndata: b\n\nretry: abc\ndata: c\n\n")
	if frames[0].Retry != minRetryMs {
		t.Fatalf("low retry must clamp to %d, got %d", minRetryMs, frames[0].Retry)
	}
	if frames[1].Retry != maxRetryMs {
		t.Fatalf("high retry must clamp to %d, got %d", maxRetryMs, frames[1].Retry)
	}
	if frames[2].Retry != -1 {
		t.Fatalf("non-numeric retry must be ignored, got %d", frames[2].Retry)
	}
}

func TestParseStripsBOM(t *testing.T) {
	frames := collect(t, "\uFEFFdata: hi\n\n")
	if len(frames) != 1 || frames[0].Data != "hi" {
		t.Fatalf("unexpected frames %#v", frames)
	}
}

// 服务端没补空行就断开时，最后一条事件不能丢。
func TestParseDispatchesAtEOF(t *testing.T) {
	frames := collect(t, "data: last")
	if len(frames) != 1 || frames[0].Data != "last" {
		t.Fatalf("unexpected frames %#v", frames)
	}
}

// 单条事件超过 1 MB 时保留前缀并标记，界面据此提示"已截断"。
func TestParseTruncatesLargeEvent(t *testing.T) {
	line := strings.Repeat("x", MaxEventBytes/2+100)
	frames := collect(t, "data: "+line+"\ndata: "+line+"\n\n")
	if len(frames) != 1 {
		t.Fatalf("expected 1 frame, got %d", len(frames))
	}
	frame := frames[0]
	if !frame.Truncated {
		t.Fatal("event over the cap must be marked truncated")
	}
	if frame.Bytes != (MaxEventBytes/2+100)*2 {
		t.Fatalf("bytes must report the original size, got %d", frame.Bytes)
	}
	if len(frame.Data) > MaxEventBytes {
		t.Fatalf("data must stay under the cap, got %d", len(frame.Data))
	}
}

// 超长单行（没有换行）也必须被截断，而不是无限增长。
func TestParseTruncatesLongLine(t *testing.T) {
	line := strings.Repeat("x", MaxLineBytes+100)
	frames := collect(t, "data: "+line+"\n\n")
	if len(frames) != 1 || !frames[0].Truncated {
		t.Fatalf("unexpected frames %#v", frames)
	}
	if len(frames[0].Data) > MaxLineBytes {
		t.Fatalf("line must be capped, got %d bytes", len(frames[0].Data))
	}
}
