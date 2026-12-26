package skill

// 2026-12-26 审计回归（skillkit#189）：scanAliases 锁外读盘完成后无条件回写
// 会打赢读盘期间发生的 Invalidate/Resolve 清空，把陈旧别名表复生。现别名表
// 带代数（aliasGen），Invalidate/外部 Resolve 清空时递增，扫描回写前校验。

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestInvalidateBeatenByInFlightAliasScanWriteBack_Issue189(t *testing.T) {
	root := t.TempDir()
	alphaDir := filepath.Join(root, "alpha")
	if err := os.MkdirAll(alphaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldMD := "---\nname: Beta Alias\ndescription: 旧展示名\n---\n\nbody\n"
	if err := os.WriteFile(filepath.Join(alphaDir, "SKILL.md"), []byte(oldMD), 0o644); err != nil {
		t.Fatal(err)
	}
	newMD := "---\nname: New Alias\ndescription: 新展示名\n---\n\nbody\n"
	// zbroken：目录形态的 SKILL.md——stat 成功、ReadFile 报 EISDIR，ListSkills
	// 的 Resolve 失败 → OnCorrupt 在扫描中段确定性触发。
	if err := os.MkdirAll(filepath.Join(root, "zbroken", "SKILL.md"), 0o755); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var events []string
	armed := false
	p := NewFileProvider(root)
	p.OnCorrupt = func(name string, err error) {
		mu.Lock()
		defer mu.Unlock()
		if !armed {
			return
		}
		armed = false
		if werr := os.WriteFile(filepath.Join(alphaDir, "SKILL.md"), []byte(newMD), 0o644); werr != nil {
			t.Errorf("改写失败: %v", werr)
		}
		events = append(events, "edit(old->new)")
		p.Invalidate("alpha")
		events = append(events, "invalidate(alpha)")
	}

	ctx := context.Background()
	mu.Lock()
	armed = true
	mu.Unlock()

	_, _ = p.CanonicalName(ctx, "Beta Alias")

	// 盘面确已是新名：编辑确实发生在扫描中段、Invalidate 确已执行。
	b, rerr := os.ReadFile(filepath.Join(alphaDir, "SKILL.md"))
	if rerr != nil || !strings.Contains(string(b), "New Alias") {
		t.Fatalf("盘上内容未变成新名，时序编排失效: %v %q", rerr, string(b))
	}

	if got, ok := p.CanonicalName(ctx, "Beta Alias"); ok {
		t.Errorf("Invalidate 已执行，旧别名 %q 仍解析到 %q（扫描回写击穿失效契约）", "Beta Alias", got)
	}
	if _, ok := p.CanonicalName(ctx, "New Alias"); !ok {
		t.Errorf("新别名 %q 解析失败（陈旧表把它挡在外面，直到下一次失效才会重扫）", "New Alias")
	}
}

// TestAliasScanWriteBackNormal_Issue189 无并发失效时首扫仍能写入别名表
// （scanAliases 内嵌 Resolve 不推进代数，代数校验不得误杀正常路径）。
func TestAliasScanWriteBackNormal_Issue189(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "alpha")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "---\nname: Beta Alias\ndescription: d\n---\nbody\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	p := NewFileProvider(root)
	ctx := context.Background()
	if got, ok := p.CanonicalName(ctx, "Beta Alias"); !ok || got != "alpha" {
		t.Fatalf("首扫别名解析失败: got=%q ok=%v", got, ok)
	}
	// 缓存命中路径同样可用（别名表已写入）。
	if got, ok := p.CanonicalName(ctx, "Beta Alias"); !ok || got != "alpha" {
		t.Fatalf("二次别名解析失败: got=%q ok=%v", got, ok)
	}
}
