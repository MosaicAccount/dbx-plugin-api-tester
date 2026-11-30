// Package ssetool 实现 Server-Sent Events：解析事件流、维持会话、按批投递。
//
// 分三层：
//   - parser.go 只做字节 → Frame 的解析，不碰时钟、网络、会话；
//   - session.go 把 Frame 放进队列并维护连接生命周期（空闲、总时长、终止原因）；
//   - manager.go 是会话表与 janitor，RPC 层只和它打交道。
//
// 不引入第三方 SSE 库：协议本身只是行解析，而现成库普遍把重连与 Last-Event-ID
// 语义包在读取循环里，接不进"队列 + 单飞 wait + 上限"的会话模型。
package ssetool

import (
	"bufio"
	"io"
	"strconv"
	"strings"
)

const (
	// MaxEventBytes 是单条事件 data 的上限。
	//
	// 超过就截断并标记：一条 4 MB 的事件穿过 JSON-RPC 会拖垮整个界面，
	// 而调试时看前缀已经足够判断内容。
	MaxEventBytes = 1 << 20
	// MaxLineBytes 是单行上限。bufio.Scanner 默认 64 KB，大事件会直接报错，
	// 所以这里用 bufio.Reader 自己切行并显式限幅。
	MaxLineBytes = 1 << 20

	minRetryMs = 100
	maxRetryMs = 60000
)

// Frame 是解析器吐出的一条记录：要么是事件，要么是注释（心跳）。
type Frame struct {
	Kind string // FrameEvent | FrameComment
	Type string // event 字段；缺省为 "message"
	ID   string // 事件 id；块内没写时沿用上一个，便于界面持续显示
	Data string // 多行 data 用 \n 连接
	// Retry 是服务端建议的重连间隔（毫秒）；-1 表示本次事件没带。
	// v1 不自动重连，但它仍然展示在界面上，方便核对服务端配置。
	Retry int
	// Bytes 是 data 的原始字节数（截断前），用来显示"本来有多大"。
	Bytes     int
	Truncated bool
}

const (
	FrameEvent   = "event"
	FrameComment = "comment"
)

const defaultEventType = "message"

// block 是一次事件块（两次空行之间）的累积状态。
//
// 它挂在 Parser 上而不是 Next 的局部变量：注释行会立刻返回给会话当心跳，
// 如果状态在栈上就会丢，块被心跳打断后 data 就少了一段。
type block struct {
	lines     []string
	size      int
	truncated bool
	eventType string
	id        string
	hasID     bool
	retry     int
}

func (b *block) reset() { *b = block{retry: -1} }

// Parser 按 WHATWG EventSource 的解析规则逐帧读取事件流。
type Parser struct {
	reader    *bufio.Reader
	firstLine bool
	lastID    string
	block     block
}

// NewParser 从响应体构造解析器。调用方负责关闭底层 reader。
func NewParser(reader io.Reader) *Parser {
	parser := &Parser{
		reader:    bufio.NewReaderSize(reader, 64*1024),
		firstLine: true,
	}
	parser.block.reset()
	return parser
}

// Next 返回下一条记录；流正常结束返回 io.EOF，读取失败返回原始错误。
func (p *Parser) Next() (*Frame, error) {
	for {
		line, lineTruncated, err := p.readLine()
		if err != nil {
			if err == io.EOF && len(p.block.lines) > 0 {
				// 服务端没补最后一个空行就断开：按规范把已收的 data 派发掉，
				// 否则最后一条事件会凭空消失。
				return p.dispatch(), nil
			}
			return nil, err
		}

		if p.firstLine {
			p.firstLine = false
			line = strings.TrimPrefix(line, "\uFEFF")
		}
		if line == "" {
			if len(p.block.lines) > 0 {
				return p.dispatch(), nil
			}
			// 没有 data 的块不派发；event 类型随块结束一起重置，id 保留。
			p.block.reset()
			continue
		}

		if strings.HasPrefix(line, ":") {
			// 注释就是心跳：立刻交给会话续命，事件块的累积状态留在 Parser 里。
			return &Frame{
				Kind:  FrameComment,
				Data:  strings.TrimPrefix(line[1:], " "),
				Bytes: len(line) - 1,
			}, nil
		}

		p.consume(line)
		if lineTruncated {
			// 截断标记在 consume 之后打：否则 data 行会因为"已截断"被整行跳过。
			p.block.truncated = true
		}
	}
}

// consume 把一个字段行并入当前事件块。
func (p *Parser) consume(line string) {
	field, value := line, ""
	if index := strings.IndexByte(line, ':'); index >= 0 {
		field = line[:index]
		value = line[index+1:]
		// 规范只允许一个前导空格；多出来的空格属于值本身。
		value = strings.TrimPrefix(value, " ")
	}

	b := &p.block
	switch field {
	case "data":
		b.size += len(value)
		if b.truncated {
			return
		}
		if b.size > MaxEventBytes {
			b.truncated = true
			return
		}
		b.lines = append(b.lines, value)
	case "event":
		b.eventType = value
	case "id":
		// 含 NUL 的 id 必须整条忽略，否则会污染 Last-Event-ID。
		if strings.ContainsRune(value, '\x00') {
			return
		}
		b.id = value
		b.hasID = true
	case "retry":
		if value == "" || !isDigits(value) {
			return
		}
		milliseconds, err := strconv.Atoi(value)
		if err != nil {
			return
		}
		if milliseconds < minRetryMs {
			milliseconds = minRetryMs
		}
		if milliseconds > maxRetryMs {
			milliseconds = maxRetryMs
		}
		b.retry = milliseconds
	}
}

// dispatch 把当前块变成一帧事件并重置块。
func (p *Parser) dispatch() *Frame {
	b := &p.block
	id := p.lastID
	if b.hasID {
		id = b.id
		p.lastID = b.id
	}
	frame := &Frame{
		Kind:      FrameEvent,
		Type:      b.eventType,
		ID:        id,
		Data:      strings.Join(b.lines, "\n"),
		Retry:     b.retry,
		Bytes:     b.size,
		Truncated: b.truncated,
	}
	if frame.Type == "" {
		frame.Type = defaultEventType
	}
	b.reset()
	return frame
}

// readLine 按 CRLF / LF / CR 切行，并把超长行截断到 MaxLineBytes。
//
// 不用 bufio.Scanner：它的 token 上限默认 64 KB，而 SSE 单条事件允许到 1 MB。
func (p *Parser) readLine() (string, bool, error) {
	var line []byte
	truncated := false
	for {
		value, err := p.reader.ReadByte()
		if err != nil {
			if err == io.EOF {
				if len(line) == 0 && !truncated {
					return "", false, io.EOF
				}
				// 最后一行没有换行符：仍然是一条有效行。
				return string(line), truncated, nil
			}
			return "", false, err
		}

		switch value {
		case '\n':
			return string(line), truncated, nil
		case '\r':
			// CRLF 里的 LF 要一起吞掉，否则会多出一个空行、提前派发事件。
			if next, peekErr := p.reader.Peek(1); peekErr == nil && next[0] == '\n' {
				_, _ = p.reader.ReadByte()
			}
			return string(line), truncated, nil
		default:
			if len(line) < MaxLineBytes {
				line = append(line, value)
			} else {
				truncated = true
			}
		}
	}
}

func isDigits(value string) bool {
	for _, character := range value {
		if character < '0' || character > '9' {
			return false
		}
	}
	return true
}
