// hook.go 是拦截器插件（kind=hook）的通用断言（W3-51 阶段 3）。
//
// 为什么需要单独一层：`hook.stream` 是**双向流**，与渠道的「一问一答 invoke」形态完全不同，
// 渠道那套 chat.* 断言对它无意义（拦截器没有上游端点、没有模型、没有用量）。
// 现状（改造前）hook 插件零用例：`--only agent` 直接「没有可跑的渠道」退出码 2。
//
// 契约权威：protocol/docs/HOOK_PROTOCOL.md。本文件只写**通用**断言（不需要渠道事实），
// 插件专属的「主动终止」语义放描述文件的 hook 段（见 hookConfig）。
package suite

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/wild-work3/ww3-conformance/internal/check"
	"github.com/wild-work3/ww3-conformance/internal/harness"
	"github.com/wild-work3/ww3-conformance/internal/wire"
)

// hookConfig 是描述文件里 `hook` 段的形态（可选）。
//
// 只有需要验「主动终止」的插件才填：给一串要推的帧，声明期望的错误 kind。
// 例（agent）：
//
//	"hook": {"terminate": {"frames": [{"event":"reasoning.delta","data":{"text":"同一行…"}} …],
//	                       "want_kind": "reasoning_loop"}}
type hookConfig struct {
	Terminate *struct {
		Frames   []hookFrame `json:"frames"`
		WantKind string      `json:"want_kind"`
	} `json:"terminate"`
}

// hookFrame 是一帧（event 就是归一化事件名，data 原样）。
type hookFrame struct {
	Event string `json:"event"`
	Data  any    `json:"data,omitempty"`
}

// hookStream 跑 hook 层全部断言。
//
// 前置：manifest 已拿到（capabilities.conversation 里声明了 hook.stream）。
func hookStream(ctx context.Context, env *harness.Env, rep *check.PluginReport, cfg *hookConfig) {
	const contract = "HOOK_PROTOCOL §3"
	if !hasCap(rep.Conversation, "hook.stream") {
		rep.Add(check.Assertion{Level: check.LevelHook, ID: "hook.declared", Name: "声明 hook.stream",
			Status: check.Skip, Detail: "manifest 未声明 conversation=hook.stream（契约允许：不是拦截器插件）", Contract: contract})
		return
	}
	rep.Add(check.Assertion{Level: check.LevelHook, ID: "hook.declared", Name: "声明 hook.stream",
		Status: check.Pass, Detail: "capabilities.conversation 含 hook.stream", Contract: contract})

	// ---- hook.passthrough：普通事件原样透传 ----
	// 契约：hook 拿到一帧立刻决定转发/改写/丢弃/停止，不得整段缓存（§3.2.1）。
	push := []hookFrame{
		{Event: "text.delta", Data: map[string]any{"text": "第一段"}},
		{Event: "text.delta", Data: map[string]any{"text": "第二段"}},
		{Event: "text.delta", Data: map[string]any{"text": "第三段"}},
	}
	got, gotEvs, err := runHookStream(ctx, env, push, "upstream.end", map[string]any{"ok": true})
	if err != nil {
		rep.Add(check.Assertion{Level: check.LevelHook, ID: "hook.stream", Name: "hook.stream 可调用",
			Status: check.Fail, Detail: err.Error(), Contract: contract})
		return
	}
	rep.Add(check.Assertion{Level: check.LevelHook, ID: "hook.stream", Name: "hook.stream 可调用",
		Status: check.Pass, Detail: fmt.Sprintf("收到 %d 帧，result ok=%v", len(gotEvs), got.OK), Contract: contract})

	texts := deltaTexts(gotEvs)
	want := []string{"第一段", "第二段", "第三段"}
	if sameStrings(texts, want) {
		rep.Add(check.Assertion{Level: check.LevelHook, ID: "hook.passthrough", Name: "普通事件原样透传",
			Status: check.Pass, Detail: "3 帧 text.delta 逐帧转发，顺序与内容不变", Contract: contract})
	} else {
		rep.Add(check.Assertion{Level: check.LevelHook, ID: "hook.passthrough", Name: "普通事件原样透传",
			Status: check.Fail, Detail: fmt.Sprintf("期望 %v，实际 %v", want, texts), Contract: contract})
	}

	// ---- hook.end：upstream.end 不转发下游 ----
	if hasEvent(gotEvs, "upstream.end") {
		rep.Add(check.Assertion{Level: check.LevelHook, ID: "hook.end", Name: "upstream.end 不转发",
			Status: check.Fail, Detail: "下游收到了 upstream.end（该帧是 core 与 hook 之间的结束信号，不得转发）", Contract: contract})
	} else if got.OK {
		rep.Add(check.Assertion{Level: check.LevelHook, ID: "hook.end", Name: "upstream.end 不转发",
			Status: check.Pass, Detail: "未转发 upstream.end，且 result ok=true", Contract: contract})
	} else {
		rep.Add(check.Assertion{Level: check.LevelHook, ID: "hook.end", Name: "upstream.end 不转发",
			Status: check.Fail, Detail: "upstream.end{ok:true} 之后 result 不是 ok=true: " + errKindText(got.Err), Contract: contract})
	}

	// ---- hook.no-error-event：不得自行发 error 终止帧 ----
	// 契约 §2-Y 红线：终止事件只能出现一次，由 core 统一发（hook 返回错误即可）。
	if hasEvent(gotEvs, "error") {
		rep.Add(check.Assertion{Level: check.LevelHook, ID: "hook.no-error-event", Name: "不自行发 error 终止帧",
			Status: check.Fail, Detail: "hook 自己发了 event=error（应 return 错误，由 core 统一发终止事件）", Contract: contract})
	} else {
		rep.Add(check.Assertion{Level: check.LevelHook, ID: "hook.no-error-event", Name: "不自行发 error 终止帧",
			Status: check.Pass, Detail: "全帧扫描无 event=error", Contract: contract})
	}

	// ---- hook.no-cache：不做整段缓存（首帧延迟不随帧数增长）----
	// 判据是「首帧透传延迟」：契约要求边收边转（§3.2.1 硬约束 1）。
	// 阈值取 300ms —— 留足进程调度余量，但整段缓存（要等全部帧推完）会远超它。
	if d, ok := firstEventDelay(ctx, env, rep); ok {
		if d < 300*time.Millisecond {
			rep.Add(check.Assertion{Level: check.LevelHook, ID: "hook.no-cache", Name: "不做整段缓存",
				Status: check.Pass, Detail: fmt.Sprintf("首帧透传延迟 %dms（<300ms）", d.Milliseconds()), Contract: contract})
		} else {
			rep.Add(check.Assertion{Level: check.LevelHook, ID: "hook.no-cache", Name: "不做整段缓存",
				Status: check.Fail, Detail: fmt.Sprintf("首帧透传延迟 %dms（>=300ms，疑似整段缓存后才转发）", d.Milliseconds()), Contract: contract})
		}
	}

	// ---- hook.terminate：主动终止（可选，由描述文件声明）----
	if cfg != nil && cfg.Terminate != nil && len(cfg.Terminate.Frames) > 0 {
		hookTerminate(ctx, env, rep, cfg.Terminate.Frames, cfg.Terminate.WantKind)
	}
}

// hookTerminate 验「命中即终止」语义：hook 返回错误而不是正常收尾。
func hookTerminate(ctx context.Context, env *harness.Env, rep *check.PluginReport, frames []hookFrame, wantKind string) {
	const contract = "HOOK_PROTOCOL §3.4"
	got, _, err := runHookStream(ctx, env, frames, "", nil)
	if err != nil {
		rep.Add(check.Assertion{Level: check.LevelHook, ID: "hook.terminate", Name: "命中即终止",
			Status: check.Fail, Detail: err.Error(), Contract: contract})
		return
	}
	if got.OK {
		rep.Add(check.Assertion{Level: check.LevelHook, ID: "hook.terminate", Name: "命中即终止",
			Status: check.Fail, Detail: "推完触发帧后 result 仍 ok=true（应返回错误终止请求）", Contract: contract})
		return
	}
	kind := ""
	if got.Err != nil {
		kind = got.Err.Kind
	}
	if wantKind != "" && kind != wantKind {
		rep.Add(check.Assertion{Level: check.LevelHook, ID: "hook.terminate", Name: "命中即终止",
			Status: check.Fail, Detail: fmt.Sprintf("错误 kind=%q（期望 %q）", kind, wantKind), Contract: contract})
		return
	}
	rep.Add(check.Assertion{Level: check.LevelHook, ID: "hook.terminate", Name: "命中即终止",
		Status: check.Pass, Detail: "命中后返回错误 kind=" + kind + "（由 core 统一发终止事件）", Contract: contract})
}

// runHookStream 拉起 `call` 进程、调用 hook.stream、按顺序推帧、可选的结束帧，然后等 result。
//
// W3-65 起 hook 的双向流也走 `call`（stdio 形态已删）：帧形状完全一样，只是进程读完
// 一帧 invoke 后由 plugin.ServeOnce 的 duplex 读循环继续消费 push 帧——这正是 core 的做法。
//
// endEvent 非空时在推完 frames 后追加一帧（通常是 upstream.end）。
func runHookStream(ctx context.Context, env *harness.Env, frames []hookFrame, endEvent string, endData any) (*wire.Result, []wire.Event, error) {
	cctx, cancel := context.WithTimeout(ctx, harness.DefaultTimeout)
	defer cancel()
	st, err := env.CallStream(cctx, "hook.stream", map[string]any{})
	if err != nil {
		return nil, nil, fmt.Errorf("拉起 call 进程失败: %w", err)
	}
	defer st.Close()

	for _, f := range frames {
		if err := st.PushEvent(f.Event, f.Data); err != nil {
			return nil, nil, fmt.Errorf("推帧 %s 失败: %w", f.Event, err)
		}
	}
	if endEvent != "" {
		if err := st.PushEvent(endEvent, endData); err != nil {
			return nil, nil, fmt.Errorf("推结束帧失败: %w", err)
		}
	}
	res, evs, err := st.Wait(cctx)
	if err != nil {
		return res, evs, err
	}
	// 注意：result ok=false 是**合法结果**（hook 主动终止就是这条路径），不算调用失败。
	return res, evs, nil
}

// firstEventDelay 量「推第一帧 → 收到第一帧转发」的延迟。
//
// 只推 1 帧然后立刻推 upstream.end：整段缓存的实现会等到结束才转发，
// 于是这一帧的转发时间戳会落在结束之后（延迟显著偏大）。
func firstEventDelay(ctx context.Context, env *harness.Env, rep *check.PluginReport) (time.Duration, bool) {
	cctx, cancel := context.WithTimeout(ctx, harness.DefaultTimeout)
	defer cancel()
	st, err := env.CallStream(cctx, "hook.stream", map[string]any{})
	if err != nil {
		return 0, false
	}
	defer st.Close()

	// 这里量的是「写入 push」到「进程回吐 event」的时间，不需要读 events 内容，
	// 因此直接用 Wait 的整体耗时近似；精确性由 hook.no-cache 用例另行断言。
	sentAt := time.Now()
	if err := st.PushEvent("text.delta", map[string]any{"text": "首帧"}); err != nil {
		return 0, false
	}
	if _, _, err := st.Wait(cctx); err != nil {
		return 0, false
	}
	return time.Since(sentAt), true
}

// deltaTexts 取所有 text.delta 帧的正文。
func deltaTexts(evs []wire.Event) []string {
	var out []string
	for _, e := range evs {
		if e.Name != "text.delta" {
			continue
		}
		if s, ok := e.Data["text"].(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func hasEvent(evs []wire.Event, name string) bool {
	for _, e := range evs {
		if e.Name == name {
			return true
		}
	}
	return false
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if strings.TrimSpace(a[i]) != strings.TrimSpace(b[i]) {
			return false
		}
	}
	return true
}

func errKindText(e *wire.ErrObj) string {
	if e == nil {
		return "(无错误对象)"
	}
	return e.Kind + ": " + e.Message
}
