package suite

// tools_test.go 是 PLUGIN_TOOLS.md（W3-96）结构断言的**负对照**：故意造错的 manifest 必须被判 FAIL。

import (
	"strings"
	"testing"

	"github.com/wild-work3/ww3-conformance/internal/check"
)

func tool(id, desc string, extra map[string]any) map[string]any {
	t := map[string]any{"id": id, "description": desc}
	for k, v := range extra {
		t[k] = v
	}
	return t
}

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
		tool("query", "查询", map[string]any{
			"params": map[string]any{
				"text":  map[string]any{"type": "string", "required": true},
				"limit": map[string]any{"type": "integer"},
			},
		}),
		tool("parse", "解析", map[string]any{
			"params": map[string]any{
				"config-file": map[string]any{"type": "file", "required": true},
				"out":         map[string]any{"type": "output_file"},
			},
		}),
	})
	for _, id := range []string{"tools.shape", "tools.ids-unique"} {
		if st, detail := statusOf(as, id); st != check.Pass {
			t.Fatalf("%s 应 PASS，实际 %v（%s）", id, st, detail)
		}
	}
}

func TestToolsStructRejects(t *testing.T) {
	cases := []struct {
		name  string
		list  []map[string]any
		id    string
		words string
	}{
		{
			name:  "id 非法（大写）",
			list:  []map[string]any{tool("Conv-List", "x", nil)},
			id:    "tools.shape",
			words: "id 非法",
		},
		{
			name:  "缺 description",
			list:  []map[string]any{tool("conv-list", "  ", nil)},
			id:    "tools.shape",
			words: "缺 description",
		},
		{
			name:  "旧 method 字段",
			list:  []map[string]any{tool("conv-list", "x", map[string]any{"method": "conv.list"})},
			id:    "tools.shape",
			words: "旧字段 method 已删除",
		},
		{
			name:  "旧 exec 子对象",
			list:  []map[string]any{tool("conv-list", "x", map[string]any{"exec": map[string]any{"kind": "rpc"}})},
			id:    "tools.shape",
			words: "旧字段 exec 已删除",
		},
		{
			name:  "旧 output 字段",
			list:  []map[string]any{tool("conv-list", "x", map[string]any{"output": "json"})},
			id:    "tools.shape",
			words: "旧字段 output 已删除",
		},
		{
			name:  "旧 default_enabled",
			list:  []map[string]any{tool("conv-list", "x", map[string]any{"default_enabled": true})},
			id:    "tools.shape",
			words: "旧字段 default_enabled 已删除",
		},
		{
			name:  "params 不是对象",
			list:  []map[string]any{tool("conv-list", "x", map[string]any{"params": []any{"a"}})},
			id:    "tools.shape",
			words: "params 必须是参数对象",
		},
		{
			name: "参数名非法",
			list: []map[string]any{tool("conv-list", "x", map[string]any{
				"params": map[string]any{"Bad": map[string]any{"type": "string"}},
			})},
			id:    "tools.shape",
			words: "参数名非法",
		},
		{
			name: "参数 type 非法",
			list: []map[string]any{tool("conv-list", "x", map[string]any{
				"params": map[string]any{"x": map[string]any{"type": "array", "items": map[string]any{"format": "file"}}},
			})},
			id:    "tools.shape",
			words: "type 非法",
		},
		{
			name: "输出参数不能 required",
			list: []map[string]any{tool("conv-list", "x", map[string]any{
				"params": map[string]any{"out": map[string]any{"type": "output_file", "required": true}},
			})},
			id:    "tools.shape",
			words: "不能 required",
		},
		{
			name: "id 重复",
			list: []map[string]any{
				tool("conv-list", "x", nil),
				tool("conv-list", "y", nil),
			},
			id:    "tools.ids-unique",
			words: "id 重复",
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

func TestToolsUndeclared(t *testing.T) {
	rep := &check.PluginReport{PluginID: "x"}
	tools(rep, map[string]any{"id": "x"})
	if len(rep.Checks) != 1 || rep.Checks[0].ID != "tools.undeclared" || rep.Checks[0].Status != check.Skip {
		t.Fatalf("未声明 tools 应只出一条 SKIP，实际 %+v", rep.Checks)
	}
}
