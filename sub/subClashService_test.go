package sub

import "testing"

// TestBuildClashGroupsMultiline 验证多节点订阅输出结构：url-test「自动」组 + PROXY select + GEOIP 分流规则。
func TestBuildClashGroupsMultiline(t *testing.T) {
	names := []string{"V4主", "V4备", "UDP备"}
	groups, rules := buildClashGroups(names)

	if len(groups) != 2 {
		t.Fatalf("groups 数量 = %d, want 2", len(groups))
	}

	auto := groups[0]
	if auto["name"] != "自动" || auto["type"] != "url-test" {
		t.Fatalf("第一个组应为「自动」url-test, got %v", auto)
	}
	proxies, _ := auto["proxies"].([]string)
	if len(proxies) != 3 {
		t.Fatalf("自动组应包含 3 个节点, got %v", proxies)
	}

	sel := groups[1]
	if sel["name"] != "PROXY" || sel["type"] != "select" {
		t.Fatalf("第二个组应为 PROXY select, got %v", sel)
	}
	selProxies, _ := sel["proxies"].([]string)
	if len(selProxies) == 0 || selProxies[0] != "自动" {
		t.Fatalf("PROXY 组默认应选「自动」, got %v", selProxies)
	}

	if len(rules) != 2 || rules[0] != "GEOIP,CN,DIRECT" || rules[1] != "MATCH,PROXY" {
		t.Fatalf("rules = %v, want [GEOIP,CN,DIRECT MATCH,PROXY]", rules)
	}
}
