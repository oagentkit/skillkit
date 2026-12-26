package pack

// 2026-12-26 审计回归（skillkit#191）：LoadToolManifests 同时接受 .yaml 与
// .yml 清单后缀——此前 .yml 被静默忽略，契约面缺一份且零信号。

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestYmlManifestLoaded_Issue191(t *testing.T) {
	fsys := fstest.MapFS{
		"_shared/mcp/koko.yaml": mf("name: koko\nversion: 1.0.0\ntools:\n  - name: jmsx_exec\n    desc: 执行\n"),
		"_shared/mcp/other.yml": mf("name: other\nversion: 1.0.0\ntools:\n  - name: t1\n    desc: 测试\n"),
		"_shared/mcp/README.md": mf("说明文件，不属于清单面"),
	}
	out, warns, err := LoadToolManifests(fsys)
	if err != nil {
		t.Fatalf("LoadToolManifests: %v", err)
	}
	if len(warns) != 0 {
		t.Fatalf("正常 .yml/.yaml 不应有警告: %v", warns)
	}
	if len(out) != 2 {
		t.Fatalf("应装载 2 份清单，实得 %d: %v", len(out), out)
	}
	if m := out["other"]; m == nil || m.Server != "other" || m.From != LayoutBaseline || !m.Has("t1") {
		t.Fatalf(".yml 清单装载不符: %+v", m)
	}
	if m := out["koko"]; m == nil || !m.Has("jmsx_exec") {
		t.Fatalf(".yaml 基线未装载: %+v", m)
	}
}

func TestYmlManifestOverridesBaseline_Issue191(t *testing.T) {
	fsys := fstest.MapFS{
		"_shared/mcp/sec.yaml": mf("name: sec\nversion: 1.0.0\ntools:\n  - {name: collect, desc: 采集}\n"),
		"k8s/mcp/sec.yml":      mf("name: sec\nversion: 2.0.0\ntools:\n  - {name: inspect, desc: 巡检}\n"),
	}
	out, warns, err := LoadToolManifests(fsys)
	if err != nil {
		t.Fatalf("LoadToolManifests: %v", err)
	}
	if len(warns) != 0 {
		t.Fatalf("包 .yml 整文件覆盖基线不应有警告: %v", warns)
	}
	sec := out["sec"]
	if sec == nil || sec.From != "k8s" || sec.Version != "2.0.0" || !sec.Has("inspect") || sec.Has("collect") {
		t.Fatalf("包 .yml 应整文件替换 _shared 基线: %+v", sec)
	}
}

func TestSameDirYamlAndYmlConflict_Issue191(t *testing.T) {
	fsys := fstest.MapFS{
		"_shared/mcp/dup.yaml": mf("name: dup\nversion: 1.0.0\ntools:\n  - {name: from_yaml, desc: yaml}\n"),
		"_shared/mcp/dup.yml":  mf("name: dup\nversion: 2.0.0\ntools:\n  - {name: from_yml, desc: yml}\n"),
	}
	out, warns, err := LoadToolManifests(fsys)
	if err != nil {
		t.Fatalf("LoadToolManifests: %v", err)
	}
	dup := out["dup"]
	if dup == nil || dup.Version != "1.0.0" || !dup.Has("from_yaml") || dup.Has("from_yml") {
		t.Fatalf("同目录双后缀应 .yaml 生效: %+v", dup)
	}
	found := false
	for _, w := range warns {
		if strings.Contains(w, "dup") && strings.Contains(w, ".yml") {
			found = true
		}
	}
	if !found {
		t.Fatalf("同目录双后缀并存应产警告: %v", warns)
	}
}
