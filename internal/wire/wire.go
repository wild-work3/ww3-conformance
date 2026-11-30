// Package wire 是最小 JSONL RPC 线协议实现（W3-28 路②：按文本契约自实现，不复制 main/protocol）。
//
// 准入测试的父进程扮演 core 的角色：spawn 插件、下发 invoke、收 event/result。
// 只实现测试需要的那部分语义（invoke/event/result/push + 超时 + 强杀），
// 契约权威仍是 protocol/docs/PLUGIN_PROTOCOL.md 与 protocol/docs/IPC_CHAT.md。
package wire

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// 帧操作（PLUGIN_PROTOCOL §3）。
const (
	OpInvoke = "invoke"
	OpEvent  = "event"
	OpResult = "result"
	OpPush   = "push"
)

// MaxFrame 单帧上限，与 main/protocol/jsonl 的 Decoder 保持一致（64MB）。
const MaxFrame = 64 << 20

// Frame 是一行 JSONL。
type Frame struct {
	V      int             `json:"v,omitempty"`
	ID     string          `json:"id,omitempty"`
	Op     string          `json:"op,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Event  string          `json:"event,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
	OK     *bool           `json:"ok,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *ErrObj         `json:"error,omitempty"`
}

// ErrObj 是统一错误结构（PLUGIN_PROTOCOL §6 / errkind）。
type ErrObj struct {
	Kind         string `json:"kind"`
	Scope        string `json:"scope"`
	Message      string `json:"message"`
	Retryable    *bool  `json:"retryable,omitempty"`
	RetryAfterMs int64  `json:"retry_after_ms,omitempty"`
	Cause        string `json:"cause,omitempty"`
}

func (e *ErrObj) Error() string {
	if e == nil {
		return "<nil>"
	}
	return fmt.Sprintf("[%s]%s: %s", e.Kind, e.Scope, e.Message)
}

// Call 是一次调用的输入。
type Call struct {
	Method  string
	Params  any
	OnEvent func(ev string, data json.RawMessage)
	// OnPush 处理对端主动推来的 push 帧（hook.stream 的请求方向；渠道插件不用）。
	OnPush func(data json.RawMessage)
}

// Result 是一次调用的输出。
type Result struct {
	Method string
	OK     bool
	Raw    json.RawMessage // result 原始 JSON（标量/对象/数组都可能）
	Obj    map[string]any  // result 为对象时的解析结果，否则 nil
	Events []Event
	Err    *ErrObj
	Took   time.Duration
	Stderr string
}

// Event 是一条事件帧。
type Event struct {
	Name string
	Data map[string]any
	Raw  json.RawMessage
}

// Text 拼接全部 text.delta。
func (r *Result) Text() string {
	var b strings.Builder
	for _, e := range r.Events {
		if e.Name == "text.delta" {
			if s, ok := e.Data["content"].(string); ok {
				b.WriteString(s)
			}
		}
	}
	return b.String()
}

// Reasoning 拼接全部 reasoning.delta。
func (r *Result) Reasoning() string {
	var b strings.Builder
	for _, e := range r.Events {
		if e.Name == "reasoning.delta" {
			if s, ok := e.Data["content"].(string); ok {
				b.WriteString(s)
			}
		}
	}
	return b.String()
}

// Finish 取 finish_reason 事件的 reason（取最后一个）。
func (r *Result) Finish() string {
	out := ""
	for _, e := range r.Events {
		if e.Name == "finish_reason" {
			if s, ok := e.Data["reason"].(string); ok {
				out = s
			}
		}
	}
	return out
}

// UsageEvent 取最后一帧 usage 事件数据。
func (r *Result) UsageEvent() map[string]any {
	var out map[string]any
	for _, e := range r.Events {
		if e.Name == "usage" {
			out = e.Data
		}
	}
	return out
}

// EventNames 返回事件名序列（判顺序/唯一性用）。
func (r *Result) EventNames() []string {
	out := make([]string, 0, len(r.Events))
	for _, e := range r.Events {
		out = append(out, e.Name)
	}
	return out
}

// RunOnce 跑一次一次性进程：stdin 写若干帧，收集 stdout 全部帧，返回退出码。
// 用于 call 形态与 CLI 便利命令（stdout 非 JSONL 的场合由调用方自己解析）。
func RunOnce(ctx context.Context, exe string, args []string, stdin []byte, env []string, timeout time.Duration) (stdout, stderr []byte, code int, err error) {
	cctx := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		cctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(cctx, exe, args...)
	cmd.Env = append(os.Environ(), env...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var ob, eb bytes.Buffer
	cmd.Stdout = &ob
	cmd.Stderr = &eb
	err = cmd.Run()
	code = 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
			err = nil
		} else if cctx.Err() != nil {
			return ob.Bytes(), eb.Bytes(), -1, fmt.Errorf("超时/取消: %w", cctx.Err())
		} else {
			return ob.Bytes(), eb.Bytes(), -1, err
		}
	}
	return ob.Bytes(), eb.Bytes(), code, nil
}

// InvokeFrames 拼一条 invoke 帧（一次性进程的 stdin）。
func InvokeFrames(calls ...Call) []byte {
	var b bytes.Buffer
	for i, c := range calls {
		p, _ := json.Marshal(c.Params)
		if c.Params == nil {
			p = nil
		}
		f := Frame{V: 1, ID: fmt.Sprintf("1%d", i), Op: OpInvoke, Method: c.Method, Params: p}
		line, _ := json.Marshal(f)
		b.Write(line)
		b.WriteByte('\n')
	}
	return b.Bytes()
}

// ParseFrames 解析一次性进程的 stdout 帧。
func ParseFrames(stdout []byte) ([]Frame, error) {
	var out []Frame
	sc := bufio.NewScanner(bytes.NewReader(stdout))
	sc.Buffer(make([]byte, 0, 1<<20), MaxFrame)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var f Frame
		if err := json.Unmarshal(line, &f); err != nil {
			return out, fmt.Errorf("非 JSONL 行: %s", truncate(string(line), 200))
		}
		out = append(out, f)
	}
	return out, sc.Err()
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
