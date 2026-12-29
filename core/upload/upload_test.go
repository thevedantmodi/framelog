package upload

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/thevedantmodi/framelog/core/db"
	"github.com/thevedantmodi/framelog/core/logging"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "contract", "v1", "valid", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Each type must carry exactly the fixture's fields and values, both ways.
func TestContractFixtures(t *testing.T) {
	for name, v := range map[string]any{
		"check-request.json":    &checkRequest{},
		"check-response.json":   &checkResponse{},
		"prepare-request.json":  &prepareRequest{},
		"prepare-response.json": &prepareResponse{},
		"process-request.json":  &processRequest{},
		"process-response.json": &processResponse{},
		"error-response.json":   &errorResponse{},
	} {
		data := fixture(t, name)
		if err := json.Unmarshal(data, v); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		again, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var want, got any
		json.Unmarshal(data, &want)
		json.Unmarshal(again, &got)
		if !reflect.DeepEqual(want, got) {
			t.Errorf("%s:\n want %v\n  got %v", name, want, got)
		}
	}
}

func TestSlugAndHash(t *testing.T) {
	if got := slugify("20261104_181217_4A66885D.JPG"); got != "20261104-181217-4a66885d" {
		t.Errorf("slugify = %q", got)
	}
	if got := slugify(strings.Repeat("a", 79) + " b.jpg"); got != strings.Repeat("a", 79) {
		t.Errorf("long slugify = %q", got)
	}
	if got := exportHash("x_4a66885d-2.jpg"); got != "4a66885d" {
		t.Errorf("exportHash = %q", got)
	}
}

func TestValidateURL(t *testing.T) {
	for _, ok := range []string{"https://photos.example.com/", "http://localhost:3000"} {
		if _, err := ValidateURL(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "http://photos.example.com", "ftp://x", "https://u:p@x.com", "https://x.com/path"} {
		if _, err := ValidateURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func script(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

type site struct {
	*httptest.Server
	processed []processRequest
	refuse    string // error code for /api/upload
	status    int    // overrides every answer when set
}

func newSite(t *testing.T) *site {
	s := &site{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/put" {
			io.Copy(io.Discard, r.Body)
			if r.Header.Get("Authorization") != "" {
				t.Error("the token was sent to storage")
			}
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-token-0123456789" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		if s.status != 0 {
			http.Error(w, "Unauthorized", s.status)
			return
		}
		switch r.URL.Path {
		case "/api/upload/check":
			var req checkRequest
			json.NewDecoder(r.Body).Decode(&req)
			res := checkResponse{OK: true}
			for _, f := range req.Files {
				result := "new"
				if strings.Contains(f.OriginalName, "-2.") {
					result = "same_shot"
				}
				res.Files = append(res.Files, checkResult{f.FriendlyName, result, f.FriendlyName, []Match{}})
			}
			json.NewEncoder(w).Encode(res)
		case "/api/upload":
			if s.refuse != "" {
				w.WriteHeader(409)
				json.NewEncoder(w).Encode(errorResponse{Error: s.refuse, Message: "no"})
				return
			}
			json.NewEncoder(w).Encode(prepareResponse{UploadURL: s.URL + "/put", Key: "originals/k.jpg", ExpiresIn: 300})
		case "/api/admin/process":
			var req processRequest
			json.NewDecoder(r.Body).Decode(&req)
			s.processed = append(s.processed, req)
			json.NewEncoder(w).Encode(processResponse{OK: true, FriendlyName: req.FriendlyName, Status: "draft"})
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func newUploader(t *testing.T, url string) (*Uploader, string) {
	t.Helper()
	dir := t.TempDir()
	web := filepath.Join(dir, "processed", "web", "2026", "11")
	if err := os.MkdirAll(web, 0o755); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(filepath.Join(dir, "catalog.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := db.InitDB(conn); err != nil {
		t.Fatal(err)
	}
	logger, err := logging.New(filepath.Join(dir, "log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { logger.Close() })
	return &Uploader{
		DB: conn, Logger: logger, ProcessedPath: filepath.Join(dir, "processed"),
		ExiftoolPath: script(t, `echo '[{"DateTimeOriginal":"2026:11:04 18:12:17","Model":"X"}]'`),
		SecurityPath: script(t, `echo test-token-0123456789`),
		URL:          func() string { return url },
	}, web
}

func write(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPlanAndUpload(t *testing.T) {
	s := newSite(t)
	u, web := newUploader(t, s.URL)
	a := write(t, filepath.Join(web, "a_0badf00d.jpg"), "one")
	write(t, filepath.Join(web, "a_0badf00d.png"), "png")
	b := write(t, filepath.Join(web, "a_0badf00d-2.jpg"), "two")
	write(t, filepath.Join(web, "clip.mov"), "no")

	plan, err := u.Plan([]string{web})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	names := map[string]bool{}
	for _, f := range plan {
		got[filepath.Base(f.Path)] = f.Result
		if f.FriendlyName != "" {
			if names[f.FriendlyName] {
				t.Errorf("two files share the link %q", f.FriendlyName)
			}
			names[f.FriendlyName] = true
		}
	}
	want := map[string]string{"a_0badf00d.jpg": "new", "a_0badf00d.png": "new", "a_0badf00d-2.jpg": "same_shot", "clip.mov": "unsupported"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("plan = %v", got)
	}
	if len(s.processed) != 0 {
		t.Fatal("a plan uploaded something")
	}

	res, err := u.Upload([]Choice{
		{Path: a, Action: ActionNew, FriendlyName: "a"},
		{Path: b, Action: ActionReplace, FriendlyName: "kyoto"},
		{Path: b, Action: ActionSkip},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Outcome != "uploaded" || res[1].Outcome != "uploaded" || res[2].Outcome != "skipped" {
		t.Fatalf("results = %+v", res)
	}
	first, second := s.processed[0], s.processed[1]
	if first.Publish || second.Publish {
		t.Error("an upload asked to publish")
	}
	if first.IfExists != "fail" || first.IfSameShot != "fail" || second.IfExists != "replace" || second.IfSameShot != "allow" {
		t.Errorf("choices: %+v %+v", first, second)
	}

	// The site says the name is used and this content went up before.
	u2 := write(t, filepath.Join(web, "c_0badf00d-2.jpg"), "one")
	plan, err = u.Plan([]string{u2})
	if err != nil || plan[0].Result != "already_uploaded" {
		t.Errorf("plan = %+v, %v", plan, err)
	}
}

func TestRefusalSkipsAndTokenStops(t *testing.T) {
	s := newSite(t)
	u, web := newUploader(t, s.URL)
	a := write(t, filepath.Join(web, "a.jpg"), "one")

	s.refuse = "same_shot"
	res, err := u.Upload([]Choice{{Path: a, Action: ActionNew}})
	if err != nil || res[0].Outcome != "skipped" {
		t.Errorf("results = %+v, %v", res, err)
	}
	s.status = http.StatusUnauthorized
	if _, err := u.Upload([]Choice{{Path: a, Action: ActionNew}}); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("err = %v", err)
	}
}

func TestOnlyWebFolder(t *testing.T) {
	u, web := newUploader(t, "http://localhost:1")
	secret := write(t, filepath.Join(u.ProcessedPath, "secret.jpg"), "x")
	link := filepath.Join(web, "link.jpg")
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{secret, link, filepath.Join(web, "..", "..", "..", "secret.jpg")} {
		if _, err := u.Plan([]string{p}); !errors.Is(err, ErrOutsideWeb) {
			t.Errorf("%s: err = %v", p, err)
		}
	}
	u.URL = func() string { return "" }
	if _, err := u.Plan(nil); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("err = %v", err)
	}
}

func TestLinkName(t *testing.T) {
	for _, tc := range []struct{ title, want string }{
		{"San José: St. Helena", "san-jose-st-helena"},
		{"2026", "2026"},
		{"", "a-0badf00d"},
		{" — ", "a-0badf00d"},
	} {
		if got := linkName(tc.title, "/x/a_0badf00d.jpg"); got != tc.want {
			t.Errorf("linkName(%q) = %q, want %q", tc.title, got, tc.want)
		}
	}
}
