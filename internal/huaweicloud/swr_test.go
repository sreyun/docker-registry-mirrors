package huaweicloud

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRegionAndPaths(t *testing.T) {
	if r, err := RegionOf("swr.cn-east-3.myhuaweicloud.com"); err != nil || r != "cn-east-3" {
		t.Fatalf("RegionOf = %q %v", r, err)
	}
	if _, err := RegionOf("registry.example.com"); err == nil {
		t.Fatal("non-SWR registry must be rejected")
	}
	if got := RepoPath("docker.io/library/nginx"); got != "docker.io%24library%24nginx" {
		t.Fatalf("RepoPath = %q", got)
	}
	if got := canonicalQuery(map[string][]string{"offset": {"0"}, "namespace": {"sre yun"}, "limit": {"100"}}); got != "limit=100&namespace=sre%20yun&offset=0" {
		t.Fatalf("canonicalQuery = %q", got)
	}
}

// 用一个按规范独立重算签名的假服务端验证：请求的路径、参数、请求头与签名一致。
func TestSignedRequests(t *testing.T) {
	const ak, sk = "AKTEST", "SKSECRET"
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		date := r.Header.Get("X-Sdk-Date")
		if _, err := time.Parse(dateFormat, date); err != nil {
			http.Error(w, "bad date", http.StatusBadRequest)
			return
		}
		sum := sha256.Sum256(body)
		path := r.URL.EscapedPath()
		if !strings.HasSuffix(path, "/") {
			path += "/"
		}
		canon := strings.Join([]string{r.Method, path, r.URL.RawQuery,
			"content-type:" + r.Header.Get("Content-Type") + "\nhost:" + r.Host + "\nx-sdk-date:" + date + "\n",
			"content-type;host;x-sdk-date", hex.EncodeToString(sum[:])}, "\n")
		cs := sha256.Sum256([]byte(canon))
		mac := hmac.New(sha256.New, []byte(sk))
		mac.Write([]byte("SDK-HMAC-SHA256\n" + date + "\n" + hex.EncodeToString(cs[:])))
		want := fmt.Sprintf("SDK-HMAC-SHA256 Access=%s, SignedHeaders=content-type;host;x-sdk-date, Signature=%s", ak, hex.EncodeToString(mac.Sum(nil)))
		if r.Header.Get("Authorization") != want {
			http.Error(w, "signature mismatch", http.StatusUnauthorized)
			return
		}
		seen = append(seen, r.Method+" "+r.URL.EscapedPath()+"?"+r.URL.RawQuery+" "+string(body))
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v2/manage/repos":
			if r.URL.Query().Get("offset") == "0" {
				var items []string
				for i := 0; i < 100; i++ {
					items = append(items, fmt.Sprintf(`{"name":"docker.io/x/r%d","is_public":true}`, i))
				}
				fmt.Fprint(w, "["+strings.Join(items, ",")+"]")
			} else {
				fmt.Fprint(w, `[{"name":"files/github.com/a/b","tags":["v1__f"],"is_public":true,"size":10}]`)
			}
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/tags"):
			fmt.Fprint(w, `[{"Tag":"1.27","size":5,"updated":"2026-01-01T00:00:00Z"}]`)
		default:
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{}`)
		}
	}))
	defer srv.Close()

	c := &Client{AK: ak, SK: sk, Endpoint: srv.URL, HTTP: srv.Client(), now: time.Now}
	ctx := context.Background()
	if err := c.SetPublic(ctx, "sreyun", "docker.io/library/nginx"); err != nil {
		t.Fatal(err)
	}
	repos, err := c.ListRepos(ctx, "sreyun")
	if err != nil || len(repos) != 101 || repos[100].Name != "files/github.com/a/b" {
		t.Fatalf("ListRepos: %d %v", len(repos), err)
	}
	tags, err := c.ListTags(ctx, "sreyun", "docker.io/library/nginx")
	if err != nil || len(tags) != 1 || tags[0].Tag != "1.27" {
		t.Fatalf("ListTags: %+v %v", tags, err)
	}
	if err := c.DeleteTag(ctx, "sreyun", "docker.io/library/nginx", "1.27"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(seen[0], "PATCH /v2/manage/namespaces/sreyun/repos/docker.io%24library%24nginx") || !strings.Contains(seen[0], `{"is_public":true}`) {
		t.Fatalf("unexpected SetPublic request: %s", seen[0])
	}
	if !strings.HasPrefix(seen[len(seen)-1], "DELETE /v2/manage/namespaces/sreyun/repos/docker.io%24library%24nginx/tags/1.27") {
		t.Fatalf("unexpected DeleteTag request: %s", seen[len(seen)-1])
	}

	// 签名错误（SK 不对）时返回 APIError，不重试
	bad := &Client{AK: ak, SK: "wrong", Endpoint: srv.URL, HTTP: srv.Client(), now: time.Now}
	err = bad.SetPublic(ctx, "sreyun", "x/y")
	if e, ok := err.(*APIError); !ok || e.Status != http.StatusUnauthorized {
		t.Fatalf("want APIError 401, got %v", err)
	}
}
