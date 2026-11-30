package suite

// tools_test.go 是 PLUGIN_TOOLS.md 结构断言的**负对照**：故意造错的 manifest 必须被判 FAIL。
//
// 只测 toolsStruct（纯 manifest 分析），不启进程、不出网——工具层最容易错的地方就是
// 「声明看着对、core 派发时才炸」，而那一层正好可以离线验完。

import (
	"strings"
	"testing"

	"github.com/wild-work3/ww3-conformance/internal/check"
)

// tool 构造一条工具声明（map 直写，模拟 manifest 解出来的形状）。
func tool(id, desc, method string, extra map[string]any) map[string]any {
	t := map[string]any{"id": id, "description": desc}
	if method != "" {
		t["method"] = method
	}
	for k, v := range extra {
		t[k] = v
	}
	return t
}

// statusOf 从断言集合里取某条的状态。
func statusOf(as []check.Assertion, id string) (check.Status, string) {
	for _, a := range as {
		if a.ID == id {
			return a.Status, a.Detail
		}
	}
	return "", ""
}

func TestToolsStructPass(t *testing.T) {
	as := toolsStruct([]map[string]any{
		tool("conv-list", "列会话", "conv.list", map[string]any{"output": "json"}),
		tool("credits", "查额度", "credits.get", nil),
		tool("plain", "纯文本", "x.text", map[string]any{"output": "text"}),
	})
	for _, id := range []string{"tools.shape", "tools.ids-unique", "tools.no-secret"} {
		if st, detail := statusOf(as, id); st != check.Pass {
			t.Fatalf("%s 应 PASS，实际 %v（%s）", id, st, detail)
		}
	}
}

func TestToolsStructRejects(t *testing.T) {
	cases := []struct {
		name  string
		list  []map[string]any
		id    string // 期望被判 FAIL 的断言
		words string // detail 里应出现的关键词
	}{
		{
			name:  "id 非法（大写）",
			list:  []map[string]any{tool("Conv-List", "x", "m", nil)},
			id:    "tools.shape",
			words: "id 非法",
		},
		{
			name:  "id 太短",
			list:  []map[string]any{tool("a", "x", "m", nil)},
			id:    "tools.shape",
			words: "id 非法",
		},
		{
			name:  "缺 description",
			list:  []map[string]any{tool("conv-list", "  ", "m", nil)},
			id:    "tools.shape",
			words: "缺 description",
		},
		{
			// W3-67：单一形态后 method 是必填，没有「某种 kind 才要」的分支
			name:  "缺 method",
			list:  []map[string]any{tool("conv-list", "x", "", nil)},
			id:    "tools.shape",
			words: "缺 method",
		},
		{
			// 旧 exec{kind} 形状必须被判错，不能静默忽略
			name:  "旧 exec 子对象",
			list:  []map[string]any{{"id": "conv-list", "description": "x", "exec": map[string]any{"kind": "rpc", "method": "conv.list"}}},
			id:    "tools.shape",
			words: "exec 子对象已淘汰",
		},
		{
			name:  "output 非法",
			list:  []map[string]any{tool("conv-list", "x", "m", map[string]any{"output": "xml"})},
			id:    "tools.shape",
			words: "output 非法",
		},
		{
			// 已删的旧枚举值必须被拒
			name:  "output=file 已删",
			list:  []map[string]any{tool("conv-list", "x", "m", map[string]any{"output": "file"})},
			id:    "tools.shape",
			words: "output 非法",
		},
		{
			name:  "output=stream 已删",
			list:  []map[string]any{tool("conv-list", "x", "m", map[string]any{"output": "stream"})},
			id:    "tools.shape",
			words: "output 非法",
		},
		{
			name:  "params 不是对象",
			list:  []map[string]any{tool("conv-list", "x", "m", map[string]any{"params": []any{"a"}})},
			id:    "tools.shape",
			words: "params 必须是 JSON 对象",
		},
		{
			name: "id 重复",
			list: []map[string]any{
				tool("conv-list", "x", "a.b", nil),
				tool("conv-list", "y", "a.c", nil),
			},
			id:    "tools.ids-unique",
			words: "id 重复",
		},
		{
			name:  "description 里带凭据",
			list:  []map[string]any{tool("conv-list", "用 sk-abc123 调用", "m", nil)},
			id:    "tools.no-secret",
			words: "sk-",
		},
		{
			name:  "params 里带 Bearer",
			list:  []map[string]any{tool("conv-list", "x", "m", map[string]any{"params": map[string]any{"description": "Authorization: Bearer abc"}})},
			id:    "tools.no-secret",
			words: "Bearer ",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			as := toolsStruct(c.list)
			st, detail := statusOf(as, c.id)
			if st != check.Fail {
				t.Fatalf("%s 应 FAIL，实际 %v", c.id, st)
			}
			if !strings.Contains(detail, c.words) {
				t.Fatalf("detail 应含 %q，实际 %q", c.words, detail)
			}
		})
	}
}

// TestToolListShape：manifest.tools[] 形状不对（不是数组/元素不是对象）时返回空表，
// 由 tools.declared 的 SKIP 兜底，不 panic。
func TestToolListShape(t *testing.T) {
	if got := toolList(map[string]any{"tools": "not-an-array"}); got != nil {
		t.Fatalf("非数组应返回 nil，实际 %v", got)
	}
	if got := toolList(map[string]any{"tools": []any{"str", 1}}); len(got) != 0 {
		t.Fatalf("元素非对象应返回空表，实际 %v", got)
	}
	if got := toolList(map[string]any{"tools": []any{map[string]any{"id": "a-b"}}}); len(got) != 1 {
		t.Fatalf("正常形状应返回 1 条，实际 %v", got)
	}
}

// manifest 无 tools 时只应产生一条 SKIP（tools.declared 不出现）。
func TestToolsUndeclared(t *testing.T) {
	rep := &check.PluginReport{PluginID: "x"}
	tools(rep, map[string]any{"id": "x"})
	if len(rep.Checks) != 1 || rep.Checks[0].ID != "tools.undeclared" || rep.Checks[0].Status != check.Skip {
		t.Fatalf("未声明 tools 应只出一条 SKIP，实际 %+v", rep.Checks)
	}
}

// 能力一致性：method 不在 capabilities.control 里 → tools.method FAIL。
func TestToolsMethodDeclared(t *testing.T) {
	m := map[string]any{"tools": []any{tool("conv-list", "x", "conv.list", nil)}}

	// 没声明 → FAIL
	rep := &check.PluginReport{PluginID: "x"}
	rep.Control = []string{"models.list"}
	tools(rep, m)
	if st, d := statusOf(rep.Checks, "tools.method"); st != check.Fail {
		t.Fatalf("未声明的 method 应 FAIL，实际 %v（%s）", st, d)
	}

	// 声明了 → PASS
	rep2 := &check.PluginReport{PluginID: "x"}
	rep2.Control = []string{"models.list", "conv.list"}
	tools(rep2, m)
	if st, d := statusOf(rep2.Checks, "tools.method"); st != check.Pass {
		t.Fatalf("已声明的 method 应 PASS，实际 %v（%s）", st, d)
	}
}