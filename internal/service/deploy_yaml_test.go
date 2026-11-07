package service

import (
	"reflect"
	"strings"
	"testing"
)

// TestApplyYAMLResources_Validation 只覆盖"进入 k8s 调用之前"的校验分支：
// 非法 YAML、缺少 kind、不支持的资源类型。clientset 传 nil，任何一次 k8s 调用都会 panic，
// 因此这些用例同时保证了校验发生在真正 apply 之前。
func TestApplyYAMLResources_Validation(t *testing.T) {
	svc := &DeployService{}

	cases := []struct {
		name        string
		yaml        string
		wantErr     string
		wantPrefix  bool
		wantNoError bool
	}{
		{
			name:        "空内容",
			yaml:        "",
			wantNoError: true,
		},
		{
			name:        "只有文档分隔符",
			yaml:        "---\n---\n  \n---",
			wantNoError: true,
		},
		{
			name:       "非法 YAML",
			yaml:       "kind: [unclosed",
			wantErr:    "YAML 格式错误: ",
			wantPrefix: true,
		},
		{
			name:       "YAML 顶层不是对象",
			yaml:       "- a\n- b\n",
			wantErr:    "YAML 格式错误: ",
			wantPrefix: true,
		},
		{
			name:    "缺少 kind",
			yaml:    "apiVersion: v1\nmetadata:\n  name: zebra\n",
			wantErr: "资源缺少必要字段 (Kind: )",
		},
		{
			name:    "kind 为空字符串",
			yaml:    "kind: \"\"\nmetadata:\n  name: zebra\n",
			wantErr: "资源缺少必要字段 (Kind: )",
		},
		{
			// Secret 现在由 dynamic client 应用；没有 dynamic client 时必须明确报错，
			// 不能像旧版那样"告警后当成功"——那会让用户以为部署上去了。
			name:    "dynamic 资源在客户端缺失时报错",
			yaml:    "apiVersion: v1\nkind: Secret\nmetadata:\n  name: zebra\n",
			wantErr: "资源 Secret 需要 dynamic client，但当前未初始化",
		},
		{
			name: "多文档中有一份非法",
			// 非法文档放第一位：apply 是按文档顺序执行的，先命中 YAML 解析错误才测得到这条
			yaml:       "kind: [unclosed\n---\napiVersion: v1\nkind: Secret\nmetadata:\n  name: ok\n",
			wantErr:    "YAML 格式错误: ",
			wantPrefix: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.applyYAMLResources(nil, nil, tc.yaml, nil)
			if tc.wantNoError {
				if err != nil {
					t.Fatalf("期望成功，实际错误: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("期望错误 %q，实际为 nil", tc.wantErr)
			}
			if tc.wantPrefix {
				if !strings.HasPrefix(err.Error(), tc.wantErr) {
					t.Fatalf("错误 = %q, want 前缀 %q", err.Error(), tc.wantErr)
				}
				return
			}
			if err.Error() != tc.wantErr {
				t.Fatalf("错误 = %q, want %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestConvertMapToStringKey(t *testing.T) {
	svc := &DeployService{}

	cases := []struct {
		name string
		in   interface{}
		want interface{}
	}{
		{
			name: "标量原样返回",
			in:   "v",
			want: "v",
		},
		{
			name: "interface key 的嵌套 map",
			in: map[interface{}]interface{}{
				"a": 1,
				2:   true,
				"nested": map[interface{}]interface{}{
					"b": []interface{}{map[interface{}]interface{}{"c": "d"}},
				},
			},
			want: map[string]interface{}{
				"a": 1,
				"2": true,
				"nested": map[string]interface{}{
					"b": []interface{}{map[string]interface{}{"c": "d"}},
				},
			},
		},
		{
			name: "string key 的 map 也会递归",
			in: map[string]interface{}{
				"x": map[interface{}]interface{}{"y": 2},
			},
			want: map[string]interface{}{
				"x": map[string]interface{}{"y": 2},
			},
		},
		{
			name: "数组内的标量保持不变",
			in:   []interface{}{1, "a", nil},
			want: []interface{}{1, "a", nil},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := svc.convertMapToStringKey(tc.in)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("结果 = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestSafeExtractValue(t *testing.T) {
	svc := &DeployService{}

	cases := []struct {
		name string
		obj  map[string]interface{}
		key  string
		want string
	}{
		{"字符串去掉首尾空白", map[string]interface{}{"k": "  v  "}, "k", "v"},
		{"整数", map[string]interface{}{"k": 5}, "k", "5"},
		{"int64", map[string]interface{}{"k": int64(6)}, "k", "6"},
		{"float64 整数值不带小数点", map[string]interface{}{"k": float64(7)}, "k", "7"},
		{"float64 小数值", map[string]interface{}{"k": 1.5}, "k", "1.5"},
		{"float32 整数值", map[string]interface{}{"k": float32(3)}, "k", "3"},
		{"float32 小数值", map[string]interface{}{"k": float32(2.5)}, "k", "2.5"},
		{"布尔", map[string]interface{}{"k": true}, "k", "true"},
		{"nil 值", map[string]interface{}{"k": nil}, "k", ""},
		{"key 不存在", map[string]interface{}{"other": 1}, "k", ""},
		{"复合类型走 %v", map[string]interface{}{"k": []interface{}{1, 2}}, "k", "[1 2]"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := svc.safeExtractValue(tc.obj, tc.key); got != tc.want {
				t.Fatalf("safeExtractValue = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestExtractValueFromMetadata(t *testing.T) {
	svc := &DeployService{}

	cases := []struct {
		name string
		obj  map[string]interface{}
		key  string
		want string
	}{
		{
			name: "标准 map[string]interface{}",
			obj:  map[string]interface{}{"metadata": map[string]interface{}{"name": "app", "namespace": "prod"}},
			key:  "name",
			want: "app",
		},
		{
			name: "map[interface{}]interface{}",
			obj:  map[string]interface{}{"metadata": map[interface{}]interface{}{"name": "app"}},
			key:  "name",
			want: "app",
		},
		{
			name: "metadata 被误解析成字符串时再次解析",
			obj:  map[string]interface{}{"metadata": "name: app\nnamespace: prod\n"},
			key:  "namespace",
			want: "prod",
		},
		{
			name: "metadata 是数组",
			obj:  map[string]interface{}{"metadata": []interface{}{map[string]interface{}{"name": "app"}}},
			key:  "name",
			want: "app",
		},
		{
			name: "没有 metadata",
			obj:  map[string]interface{}{"kind": "Deployment"},
			key:  "name",
			want: "",
		},
		{
			name: "metadata 里没有该 key",
			obj:  map[string]interface{}{"metadata": map[string]interface{}{"namespace": "prod"}},
			key:  "name",
			want: "",
		},
		{
			name: "metadata 类型异常",
			obj:  map[string]interface{}{"metadata": 42},
			key:  "name",
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := svc.extractValueFromMetadata(tc.obj, tc.key); got != tc.want {
				t.Fatalf("extractValueFromMetadata = %q, want %q", got, tc.want)
			}
		})
	}
}
