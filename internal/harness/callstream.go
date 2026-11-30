package harness

// callstream.go —— hook 双向流在 `call` 形态下的夹具（W3-65：stdio 形态已删除）。
//
// `call` 与旧的 `stdio` **帧形状完全相同**（逐事件帧 + 一条 result），唯一差别是进程活多久。
// 而 core 自己就是用 `call` 做双向流的（`plugin.ServeOnce` 对 duplex 方法自带 push 读循环），
// 所以这里照 core 的做法：起一个 `call` 进程、写一帧 invoke，然后继续往 stdin 推送 push 帧，
// 直到它写回 result。

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/wild-work3/ww3-conformance/internal/wire"
)

// Stream 是一个 `call` 形态的双向流：一条 invoke + N 条 push，等一条 result。
type Stream struct {
	cmd   *exec.Cmd
	stdin *os.File

	mu      sync.Mutex // 保护 stdin 写与 closed
	closed  bool
	idReady chan struct{} // invoke 写出后关闭

	muFrames sync.Mutex
	events   []wire.Event
	result   *wire.Result
	readErr  error

	stderr  *bufCollector
	done    chan struct{}
	waitOne sync.Once
}

// bufCollector 是并发安全的 stderr 收集器（最多留 1MB，避开插件刷日志吃内存）。
type bufCollector struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (c *bufCollector) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.b.Len() < 1<<20 {
		c.b.Write(p)
	}
	return len(p), nil
}

func (c *bufCollector) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.b.String()
}

// CallStream 拉起 `call` 子进程并**先**下发 invoke，然后才允许调用方 push。
//
// 顺序是契约（与 main/protocol/rpc 的 Callback.OnID 同一条）：先写 invoke，再把 id 交付出去。
// 反过来会让 push 抢在 invoke 之前到达，一次性模式直接报「期望 op=invoke，收到 push」。
func (e *Env) CallStream(ctx context.Context, method string, params any) (*Stream, error) {
	cmd := exec.Command(e.Exe, e.argv("call", true)...)
	cmd.Env = append(os.Environ(), "WW3_DATA="+e.DataDir)
	inR, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("打开 stdin 失败: %w", err)
	}
	outR, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("打开 stdout 失败: %w", err)
	}
	in, ok := inR.(*os.File)
	if !ok {
		return nil, fmt.Errorf("stdin 不是 *os.File，无法保留写端")
	}
	sb := &bufCollector{}
	cmd.Stderr = sb
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动 %s 失败: %w", e.ID, err)
	}
	s := &Stream{cmd: cmd, stdin: in, idReady: make(chan struct{}), done: make(chan struct{}), stderr: sb}

	const id = "cs1" // 双向流一次只有一个在途调用，固定 id 足够
	pj, err := json.Marshal(params)
	if err != nil {
		s.Close()
		return nil, err
	}
	if params == nil {
		pj = nil
	}
	fr := wire.Frame{V: 1, ID: id, Op: wire.OpInvoke, Method: method, Params: pj}
	b, _ := json.Marshal(fr)
	if _, err := s.stdin.Write(append(b, '\n')); err != nil {
		s.Close()
		return nil, fmt.Errorf("写 invoke 失败: %w", err)
	}
	close(s.idReady) // invoke 已落盘，现在才允许 push

	go s.read(outR, id)
	go func() {
		select {
		case <-ctx.Done():
			s.Kill()
		case <-s.done:
		}
	}()
	return s, nil
}

// read 读 stdout：event 收进 events，result 收进 result 并结束。
func (s *Stream) read(out interface{ Read([]byte) (int, error) }, id string) {
	defer close(s.done)
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 0, 1<<20), wire.MaxFrame)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var f wire.Frame
		if err := json.Unmarshal(line, &f); err != nil {
			s.muFrames.Lock()
			if s.readErr == nil {
				s.readErr = fmt.Errorf("非 JSONL 输出（stdout 只能出协议帧）: %s", truncate(string(line), 300))
			}
			s.muFrames.Unlock()
			continue
		}
		switch f.Op {
		case wire.OpEvent:
			d := map[string]any{}
			_ = json.Unmarshal(f.Data, &d)
			s.muFrames.Lock()
			s.events = append(s.events, wire.Event{Name: f.Event, Data: d, Raw: f.Data})
			s.muFrames.Unlock()
		case wire.OpResult:
			r := &wire.Result{Method: f.Method}
			r.Raw = f.Result
			r.OK = f.OK != nil && *f.OK
			r.Err = f.Error
			if len(f.Result) > 0 {
				_ = json.Unmarshal(f.Result, &r.Obj)
			}
			s.muFrames.Lock()
			s.result = r
			s.muFrames.Unlock()
		}
	}
	s.muFrames.Lock()
	if s.readErr == nil && s.result == nil {
		s.readErr = fmt.Errorf("进程在返回 result 前退出（stderr: %s）", truncate(s.stderr.String(), 300))
	}
	s.muFrames.Unlock()
}

// PushEvent 推一帧 push（上游→hook 方向）。
func (s *Stream) PushEvent(event string, data any) error {
	select {
	case <-s.idReady:
	default:
		return fmt.Errorf("invoke 尚未写出，不能 push")
	}
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	fr := wire.Frame{V: 1, ID: "cs1", Op: wire.OpPush, Event: event, Data: b}
	raw, _ := json.Marshal(fr)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return fmt.Errorf("流已关闭")
	}
	_, err = s.stdin.Write(append(raw, '\n'))
	return err
}

// Wait 等 result（或超时/取消）。
func (s *Stream) Wait(ctx context.Context) (*wire.Result, []wire.Event, error) {
	select {
	case <-ctx.Done():
		s.muFrames.Lock()
		defer s.muFrames.Unlock()
		return s.result, s.events, fmt.Errorf("等待 result 超时/取消: %w", ctx.Err())
	case <-s.done:
	}
	// 先关 stdin 告诉它「不会再有 push」，再等它自己退；赖着不退就强杀（同 core 的 KillGrace）。
	go func() {
		time.Sleep(1500 * time.Millisecond)
		s.Kill()
	}()
	s.waitOne.Do(func() { _ = s.cmd.Wait() })
	s.muFrames.Lock()
	defer s.muFrames.Unlock()
	if s.readErr != nil && s.result == nil {
		return nil, s.events, s.readErr
	}
	return s.result, s.events, nil
}

// Close 关 stdin 并回收进程（幂等）。
func (s *Stream) Close() {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		_ = s.stdin.Close()
	}
	s.mu.Unlock()
	s.Kill()
	s.waitOne.Do(func() { _ = s.cmd.Wait() })
}

// Kill 强杀子进程（幂等）。
func (s *Stream) Kill() {
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
}
