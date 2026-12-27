package skill

import "testing"

// AsSkillTool 的 Provider 为 typed-nil（接口非 nil、持有 nil 指针）时必须
// 构造期报错，不得放行到 use_skill 执行期在 Resolve 上 panic。
func TestAsSkillToolRejectsTypedNilProvider(t *testing.T) {
	var p *FileProvider
	if _, err := AsSkillTool(p, nil); err == nil {
		t.Fatal("typed-nil Provider 应返回构造期错误")
	}
}
