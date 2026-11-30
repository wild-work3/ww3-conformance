package suite

// tools 校验 manifest.tools[]（插件工具总线，契约权威 protocol/docs/PLUGIN_TOOLS.md）。
//
// W3-67 起工具**只有一种执行形态**：`method` 指向一个 `capabilities.control` 方法，core 用
// `RT.Call` 派发。所以断言收敛到两条：
//   - tools.shape      结构性（id/description/method/output/params）——纯看 manifest，A 层零网络
//   - tools.rpc-method 能力一致性（method ∈ capabilities.control）——同样纯看 manifest
//
// **不做实跑断言**：method 的可调用性已由控制面层逐条验过，重复调用等于多打一次上游（AGENTS §6）。

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/wild-work3/ww3-conformance/internal/check"
)

// toolIDRe 与 meta.ValidToolID 同口径（^[a-z][a-z0-9-]{1,40}$）。
var toolIDRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,40}$`)

// toolOutputs 是 output 的封闭集合（空串视同 json）。
// 曾经的 file/stream 从未实现，已随 W3-67 删除——保留在拒绝列表里可抓住旧写法。
var toolOutputs = map[string]bool{"": true, "json": true, "text": true}

const toolContract = "PLUGIN_TOOLS.md"

func tools(rep *check.PluginReport, m map[string]any) {
	list := toolList(m)
	if len(list) == 0 {
		rep.Add(assert("tools.undeclared", "声明 tools[]", check.Skip,
			"manifest 未声明 tools（契约允许：工具是可选能力，不声明即不提供）", toolContract))
		return
	}
	rep.Add(assert("tools.declared", "声明 tools[]", check.Pass,
		fmt.Sprintf("%d 个工具", len(list)), toolContract))

	for _, a := range toolsStruct(list) {
		rep.Add(a)
	}

	// 能力一致性：method 必须在 capabilities.control 里声明（否则 core 派发前就回 not_supported）
	var rpcBad, rpcOK []string
	for _, t := range list {
		id, method := toolStr(t, "id"), toolStr(t, "method")
		if method == "" {
			continue // 结构断言已报
		}
		if hasCap(rep.Control, method) {
			rpcOK = append(rpcOK, id+"→"+method)
		} else {
			rpcBad = append(rpcBad, fmt.Sprintf("%s→%s 未在 capabilities.control 声明", id, method))
		}
	}
	if len(rpcBad) > 0 {
		rep.Add(assert("tools.method", "工具的 method 已声明为能力", check.Fail,
			strings.Join(rpcBad, "；"), toolContract+" §7"))
	} else if len(rpcOK) == 0 {
		rep.Add(assert("tools.method", "工具的 method 已声明为能力", check.Skip,
			"没有可校验的工具（结构断言已报缺 method）", toolContract+" §7"))
	} else {
		rep.Add(assert("tools.method", "工具的 method 已声明为能力", check.Pass,
			strings.Join(rpcOK, "，")+"（可调用性由控制面层覆盖，此处不重复调用）", toolContract+" §7"))
	}
}

// toolsStruct 只做**纯 manifest 分析**（结构 / id 唯一 / 凭据形状），不启进程、不出网。
// 拆出来是为了能被单测直接调用（没有真实 exe 也能验负例）。
func toolsStruct(list []map[string]any) []check.Assertion {
	var out []check.Assertion
	var shapeBad []string
	seen := map[string]bool{}
	dup := ""
	for _, t := range list {
		id := toolStr(t, "id")
		if strings.TrimSpace(id) == "" {
			shapeBad = append(shapeBad, "某项缺 id")
			continue
		}
		if seen[id] && dup == "" {
			dup = id
		}
		seen[id] = true
		if !toolIDRe.MatchString(id) {
			shapeBad = append(shapeBad, id+": id 非法（要求 ^[a-z][a-z0-9-]{1,40}$）")
		}
		if strings.TrimSpace(toolStr(t, "description")) == "" {
			shapeBad = append(shapeBad, id+": 缺 description")
		}
		if strings.TrimSpace(toolStr(t, "method")) == "" {
			shapeBad = append(shapeBad, id+": 缺 method（必须指向一个 capabilities.control 方法）")
		}
		// 旧 exec{kind} 形状已淘汰：出现即报（不做静默兼容，W3-37 定案 4）
		if _, ok := t["exec"]; ok {
			shapeBad = append(shapeBad, id+": 旧 exec 子对象已淘汰（W3-67：改用顶层 method）")
		}
		if o := toolStr(t, "output"); !toolOutputs[o] {
			shapeBad = append(shapeBad, fmt.Sprintf("%s: output 非法 %q（应 json|text）", id, o))
		}
		if p, ok := t["params"]; ok && p != nil {
			if _, isObj := p.(map[string]any); !isObj {
				shapeBad = append(shapeBad, id+": params 必须是 JSON 对象（Schema）")
			}
		}
	}
	if len(shapeBad) > 0 {
		out = append(out, assert("tools.shape", "tools[] 声明形状", check.Fail,
			strings.Join(shapeBad, "；"), toolContract+" §1"))
	} else {
		out = append(out, assert("tools.shape", "tools[] 声明形状", check.Pass,
			"id/description/method/output/params 均合法", toolContract+" §1"))
	}
	if dup != "" {
		out = append(out, assert("tools.ids-unique", "工具 id 插件内唯一", check.Fail,
			"id 重复: "+dup, toolContract+" §1"))
	} else {
		out = append(out, assert("tools.ids-unique", "工具 id 插件内唯一", check.Pass,
			fmt.Sprintf("%d 个 id 无重复", len(seen)), toolContract+" §1"))
	}
	// 凭据形状（零 token 落盘红线的延伸：工具元数据会被注入提示词/渲染成手册）
	var leak []string
	for _, t := range list {
		b := mustJSON(t)
		for _, bad := range []string{"sk-", "ghp_", "Bearer "} {
			if strings.Contains(b, bad) {
				leak = append(leak, toolStr(t, "id")+" 含 "+bad)
			}
		}
	}
	if len(leak) > 0 {
		out = append(out, assert("tools.no-secret", "工具元数据不含凭据", check.Fail,
			strings.Join(leak, "；"), toolContract+" §8"))
	} else {
		out = append(out, assert("tools.no-secret", "工具元数据不含凭据", check.Pass,
			"未检出 sk-/ghp_/Bearer 形状", toolContract+" §8"))
	}
	return out
}

// toolList 取 manifest.tools[]（形状不对时返回空表，由 tools.declared 的 SKIP 兜底）。
func toolList(m map[string]any) []map[string]any {
	arr, ok := m["tools"].([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(arr))
	for _, it := range arr {
		if t, ok := it.(map[string]any); ok {
			out = append(out, t)
		}
	}
	return out
}

// toolStr 从工具对象里按路径取字符串。
func toolStr(t map[string]any, path ...string) string { return str(t, path...) }

// mustJSON 把任意值序列化成一行 JSON（失败返回空串，调用方据此跳过）。
func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}