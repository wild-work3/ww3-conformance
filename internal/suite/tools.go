package suite

// tools 校验 manifest.tools[]（插件工具总线，契约权威 protocol/docs/PLUGIN_TOOLS.md）。
//
// W3-96 起工具是**普通 CLI 命令**（`tool --command <id> -- <参数...>`，args → stdout JSON）。
// 断言收敛到纯 manifest 分析（A 层零网络）：
//   - tools.shape       结构性（id/description/params/文件参数约束；不得出现旧字段）
//   - tools.ids-unique  工具 id 插件内唯一

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/wild-work3/ww3-conformance/internal/check"
)

// toolIDRe 与 meta.ValidToolID 同口径（^[a-z][a-z0-9-]{1,40}$）。
var toolIDRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,40}$`)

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
}

// toolsStruct 只做**纯 manifest 分析**（结构 / 参数表 / id 唯一），不启进程、不出网。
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
		// 删除的旧字段（W3-96 不做兼容）：出现即报
		for _, old := range []string{"method", "output", "exec", "default_enabled"} {
			if _, ok := t[old]; ok {
				shapeBad = append(shapeBad, id+": 旧字段 "+old+" 已删除（W3-96）")
			}
		}
		if p, ok := t["params"]; ok && p != nil {
			pm, isObj := p.(map[string]any)
			if !isObj {
				shapeBad = append(shapeBad, id+": params 必须是参数对象（参数名 -> 声明）")
			} else {
				for name, raw := range pm {
					if !paramNameRe.MatchString(name) {
						shapeBad = append(shapeBad, id+": 参数名非法 "+name)
						continue
					}
					decl, ok := raw.(map[string]any)
					if !ok {
						shapeBad = append(shapeBad, id+": 参数 "+name+" 必须是对象")
						continue
					}
					typ, _ := decl["type"].(string)
					if !validParamType(typ) {
						shapeBad = append(shapeBad, id+": 参数 "+name+" 的 type 非法 "+typ)
					}
					if _, hasReq := decl["required"]; hasReq {
						if _, isBool := decl["required"].(bool); !isBool {
							shapeBad = append(shapeBad, id+": 参数 "+name+" 的 required 必须是布尔")
						}
					}
					if typ == "output_file" || typ == "output_dir" {
						if r, _ := decl["required"].(bool); r {
							shapeBad = append(shapeBad, id+": 输出参数 "+name+" 不能 required")
						}
					}
				}
			}
		}
	}
	if len(shapeBad) > 0 {
		out = append(out, assert("tools.shape", "tools[] 声明形状", check.Fail,
			strings.Join(shapeBad, "；"), toolContract+" §2"))
	} else {
		out = append(out, assert("tools.shape", "tools[] 声明形状", check.Pass,
			"id/description/params 均合法", toolContract+" §2"))
	}
	if dup != "" {
		out = append(out, assert("tools.ids-unique", "工具 id 插件内唯一", check.Fail,
			"id 重复: "+dup, toolContract+" §2"))
	} else {
		out = append(out, assert("tools.ids-unique", "工具 id 插件内唯一", check.Pass,
			fmt.Sprintf("%d 个 id 无重复", len(seen)), toolContract+" §2"))
	}
	return out
}

var paramNameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

func validParamType(t string) bool {
	switch t {
	case "string", "integer", "number", "boolean", "string[]", "json",
		"file", "file[]", "output_file", "output_dir":
		return true
	}
	return false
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
