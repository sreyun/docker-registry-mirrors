package targets

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFlat(t *testing.T) {
	if got := Flat("docker.io/library/nginx"); got != "docker.io_library_nginx" {
		t.Fatal(got)
	}
	long := "files/github.com/some-very-long-organization-name/another-very-long-repository-name"
	got := Flat(long)
	if len(got) != 64 || !strings.HasPrefix(got, "files_github.com_some-very-long-organization-na-") {
		t.Fatalf("%q (%d)", got, len(got))
	}
}

func TestNormalizeDefaults(t *testing.T) {
	for _, c := range []struct{ reg, typ, layout string }{
		{"swr.cn-east-3.myhuaweicloud.com", TypeHuawei, LayoutNested},
		{"registry.cn-hangzhou.aliyuncs.com", TypeAliyun, LayoutFlat},
		{"myee-registry.cn-hangzhou.cr.aliyuncs.com", TypeAliyun, LayoutFlat},
		{"ccr.ccs.tencentyun.com", TypeTencent, LayoutFlat},
		{"demo.tencentcloudcr.com", TypeTencent, LayoutFlat},
		{"https://Harbor.Example.com/", TypeGeneric, LayoutNested},
	} {
		tg := Target{Registry: c.reg, Namespace: "MyOrg"}
		tg.Normalize()
		if tg.Type != c.typ || tg.Layout != c.layout || tg.Namespace != "myorg" || strings.Contains(tg.Registry, "/") {
			t.Errorf("%s → %+v", c.reg, tg)
		}
	}
	tg := Target{Registry: "http://10.0.0.1:5000", Namespace: "x", Type: "harbor"}
	tg.Normalize()
	if !tg.PlainHTTP || tg.Registry != "10.0.0.1:5000" || tg.Name != "Harbor" || tg.Layout != LayoutNested {
		t.Fatalf("%+v", tg)
	}
}

func TestValidate(t *testing.T) {
	bad := []Target{
		{Type: "x", Registry: "a.com", Namespace: "n", Layout: "nested"},
		{Type: "generic", Registry: "a.com/x", Namespace: "n", Layout: "nested"},
		{Type: "generic", Registry: "a.com", Namespace: "N$", Layout: "nested"},
		{Type: "generic", Registry: "a.com", Namespace: "n", Layout: "deep"},
		{Type: "huawei", Registry: "a.com", Namespace: "n", Layout: "nested", AK: "x"},
		{Type: "generic", Registry: "a.com", Namespace: "n", Layout: "nested", Name: "a`b"},
	}
	for _, b := range bad {
		if b.Validate() == nil {
			t.Errorf("应拒绝：%+v", b)
		}
	}
}

func TestRefAndCredentials(t *testing.T) {
	tg := Target{Registry: "registry.cn-hangzhou.aliyuncs.com", Namespace: "org", Username: "u", Password: "p"}
	tg.Normalize()
	if got := tg.Ref("docker.io/library/nginx", "1.27"); got != "registry.cn-hangzhou.aliyuncs.com/org/docker.io_library_nginx:1.27" {
		t.Fatal(got)
	}
	d := "sha256:" + strings.Repeat("a", 64)
	if got := tg.Ref("files/github.com/a/b", d); !strings.HasSuffix(got, "/org/files_github.com_a_b@"+d) {
		t.Fatal(got)
	}
	hw := Target{Type: TypeHuawei, Registry: "swr.cn-north-4.myhuaweicloud.com", AK: "AKAKAKAKAK", SK: "SKSKSKSKSK"}
	if u, p := hw.Credentials(); u != "cn-north-4@AKAKAKAKAK" || len(p) != 64 {
		t.Fatal(u, p)
	}
}

func TestClientRegistry(t *testing.T) {
	tg := Target{Registry: "registry:5000", PlainHTTP: true}
	for pub, want := range map[string]string{"": "registry:5000 true", "https://hub.example.com": "hub.example.com false", "10.0.0.1:5000": "10.0.0.1:5000 true"} {
		tg.PublicRegistry = pub
		h, plain := tg.ClientRegistry()
		if got := h + " " + map[bool]string{true: "true", false: "false"}[plain]; got != want {
			t.Errorf("%q → %s，期望 %s", pub, got, want)
		}
	}
}

func TestParseAndSave(t *testing.T) {
	s, err := Parse([]byte(`[{"type":"huawei","registry":"swr.cn-east-3.myhuaweicloud.com","namespace":"a","ak":"AKAKAKAKAK","sk":"SKSKSKSKSK","public":true},
	  {"type":"aliyun","registry":"registry.cn-hangzhou.aliyuncs.com","namespace":"b","username":"u","password":"p"},
	  {"type":"harbor","registry":"harbor.lan","namespace":"c","disabled":true}]`))
	if err != nil {
		t.Fatal(err)
	}
	p, _ := s.Primary()
	if p.Type != TypeHuawei || len(s.Extras()) != 1 || s.Extras()[0].Layout != LayoutFlat || s.Targets[0].ID != "huawei-1" {
		t.Fatalf("%+v", s)
	}
	path := filepath.Join(t.TempDir(), "t.json")
	if err := s.Save(path); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Fatalf("配置文件含密码，权限应为 0600：%v", st.Mode())
	}
	s2, err := LoadFile(path)
	if err != nil || len(s2.Targets) != 3 {
		t.Fatal(err)
	}
	for _, v := range s2.Redact() {
		if v.Password != "" || v.SK != "" {
			t.Fatal("Redact 应去掉密码")
		}
	}
	if _, err := Parse([]byte(`{"targets":[{"id":"x","registry":"a.com","namespace":"n"},{"id":"x","registry":"b.com","namespace":"n"}]}`)); err == nil {
		t.Fatal("ID 重复应报错")
	}
}

func TestFromEnv(t *testing.T) {
	t.Setenv("REGISTRY", "swr.cn-east-3.myhuaweicloud.com")
	t.Setenv("NAMESPACE", "sreyun")
	t.Setenv("HW_AK", "AKAKAKAKAK")
	t.Setenv("HW_SK", "SKSKSKSKSK")
	t.Setenv("EXTRA_REGISTRY", "registry.cn-hangzhou.aliyuncs.com")
	t.Setenv("EXTRA_NAMESPACE", "org")
	t.Setenv("EXTRA_LAYOUT", "flat")
	t.Setenv("EXTRA_USERNAME", "u")
	t.Setenv("EXTRA_PASSWORD", "p")
	s, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	p, _ := s.Primary()
	if p.Type != TypeHuawei || !p.Public || p.AK == "" || len(s.Extras()) != 1 || s.Extras()[0].Layout != LayoutFlat {
		t.Fatalf("%+v", s)
	}
}

func TestWriteAuth(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(path, []byte(`{"auths":{"other.io":{"auth":"eDp5"}},"credsStore":""}`), 0o600)
	err := WriteAuth(path, []Target{{Registry: "a.com", Username: "u", Password: "p"}, {Registry: "b.com"}})
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Auths map[string]map[string]string `json:"auths"`
	}
	b, _ := os.ReadFile(path)
	json.Unmarshal(b, &cfg)
	if cfg.Auths["other.io"]["auth"] != "eDp5" || cfg.Auths["a.com"]["auth"] != base64.StdEncoding.EncodeToString([]byte("u:p")) || cfg.Auths["b.com"] != nil {
		t.Fatalf("%s", b)
	}
}

func TestEnsureHarborProject(t *testing.T) {
	var created map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "admin" || p != "pw" {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.Method == http.MethodHead && r.URL.Query().Get("project_name") == "exists":
			w.WriteHeader(200)
		case r.Method == http.MethodHead:
			w.WriteHeader(404)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2.0/projects":
			json.NewDecoder(r.Body).Decode(&created)
			w.WriteHeader(201)
		}
	}))
	defer ts.Close()
	base := Target{Type: TypeHarbor, Registry: strings.TrimPrefix(ts.URL, "http://"), PlainHTTP: true, Username: "admin", Password: "pw", Public: true}
	tg := base
	tg.Namespace = "exists/sub"
	if c, err := EnsureHarborProject(context.Background(), tg); err != nil || c {
		t.Fatal(c, err)
	}
	tg.Namespace = "mirror"
	if c, err := EnsureHarborProject(context.Background(), tg); err != nil || !c || created["project_name"] != "mirror" {
		t.Fatal(c, err, created)
	}
	if created["metadata"].(map[string]any)["public"] != "true" {
		t.Fatal(created)
	}
	tg.Password = "bad"
	if _, err := EnsureHarborProject(context.Background(), tg); err == nil {
		t.Fatal("密码错误应报错")
	}
}

func TestJWTHasPush(t *testing.T) {
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	tok := enc(`{}`) + "." + enc(`{"access":[{"type":"repository","actions":["pull","push"]}]}`) + ".sig"
	if push, ok := jwtHasPush(tok); !push || !ok {
		t.Fatal("应有 push")
	}
	tok = enc(`{}`) + "." + enc(`{"access":[{"type":"repository","actions":["pull"]}]}`) + ".sig"
	if push, ok := jwtHasPush(tok); push || !ok {
		t.Fatal("不应有 push")
	}
	if _, ok := jwtHasPush("opaque"); ok {
		t.Fatal("非 JWT 应无法判断")
	}
}

func TestTestConnection(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/" {
			w.WriteHeader(200)
		}
	}))
	defer ts.Close()
	tg := Target{Type: TypeGeneric, Registry: strings.TrimPrefix(ts.URL, "http://"), Namespace: "mirror", PlainHTTP: true, Layout: LayoutFlat}
	checks := Test(context.Background(), tg)
	if len(checks) < 3 || !checks[0].OK || !checks[1].OK {
		t.Fatalf("%+v", checks)
	}
}

// 客户端下载脚本用 shell 计算同样的名字：printf '%s' "$path" | sha256sum | cut -c1-16
func TestFlatMatchesShell(t *testing.T) {
	got := Flat("files/github.com/some-very-long-organization-name/another-very-long-repository-name")
	if !strings.HasSuffix(got, "-670c4270bb256e3a") {
		t.Fatal(got)
	}
}

func TestFlatNoCollision(t *testing.T) {
	a, b := Flat("quay.io/foo/bar_x"), Flat("quay.io/foo_bar/x")
	if a == b {
		t.Fatalf("撞名：%s", a)
	}
	// 不含 _ 的路径与之前的版本一致
	if got := Flat("docker.io/vllm/vllm-openai"); got != "docker.io_vllm_vllm-openai" {
		t.Fatal(got)
	}
	// 伪造成「别的路径加哈希」的写法也会再加一次哈希
	victim := Flat("quay.io/foo_bar/x")
	forged := "quay.io/foo/bar/x" + victim[len("quay.io_foo_bar_x"):]
	if Flat(forged) == victim {
		t.Fatal("伪造的路径不应与其他路径撞名")
	}
	if len(Flat("files/github.com/a_b/c")) > 64 {
		t.Fatal("长度不应超过 64")
	}
}

func TestValidPathDockerNames(t *testing.T) {
	for _, p := range []string{"docker.io/foo/a--b", "docker.io/foo/a__b", "localhost:5000/app", "files/github.com/a/b.c"} {
		if !ValidPath(p) {
			t.Errorf("应接受 %q", p)
		}
	}
	for _, p := range []string{"-x/y", "a/../b", "a//b", "a/", "a b", "a/$(id)", "A/b"} {
		if ValidPath(p) {
			t.Errorf("应拒绝 %q", p)
		}
	}
}

func TestValidateMore(t *testing.T) {
	ok := Target{Type: "huawei", Registry: "swr.cn-east-3.myhuaweicloud.com", Namespace: "my__org", Layout: "nested", PublicRegistry: "http://[2001:db8::1]:5000"}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	s := Set{Targets: []Target{
		{Registry: "harbor.lan", Namespace: "a", Username: "u1", Password: "p"},
		{Registry: "harbor.lan", Namespace: "b", Username: "u2", Password: "p"},
	}}
	if err := s.Prepare(); err == nil || !strings.Contains(err.Error(), "只能使用一个账号") {
		t.Fatalf("同一地址不同账号应拒绝：%v", err)
	}
	s.Targets[1].Username = "u1"
	if err := s.Prepare(); err != nil {
		t.Fatal(err)
	}
}

func TestFromEnvHalfAKSK(t *testing.T) {
	t.Setenv("REGISTRY", "swr.cn-east-3.myhuaweicloud.com")
	t.Setenv("NAMESPACE", "my__org")
	t.Setenv("HW_AK", "AKAKAKAKAK")
	t.Setenv("HW_SK", "")
	s, err := FromEnv()
	if err != nil {
		t.Fatalf("只设置 AK 时不应报错：%v", err)
	}
	if p, _ := s.Primary(); p.AK != "" {
		t.Fatal("只有 AK 时应忽略")
	}
}
