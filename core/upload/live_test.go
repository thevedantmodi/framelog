package upload

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Runs a real upload against a Photo Maps server, e.g. `next dev` on a test
// database. Leaves a draft behind.
//
//	FRAMELOG_LIVE_URL=http://localhost:3000 FRAMELOG_LIVE_TOKEN=… \
//	FRAMELOG_LIVE_FILE=/path/x.jpg go test ./upload -run Live -v
func TestLive(t *testing.T) {
	url, token, file := os.Getenv("FRAMELOG_LIVE_URL"), os.Getenv("FRAMELOG_LIVE_TOKEN"), os.Getenv("FRAMELOG_LIVE_FILE")
	if url == "" || token == "" || file == "" {
		t.Skip("set FRAMELOG_LIVE_URL, _TOKEN and _FILE")
	}
	u, web := newUploader(t, url)
	exiftool, err := exec.LookPath("exiftool")
	if err != nil {
		t.Fatal(err)
	}
	u.ExiftoolPath = exiftool
	u.SecurityPath = script(t, "echo "+token)
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	path := write(t, filepath.Join(web, filepath.Base(file)), string(data))

	plan, err := u.Plan([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("plan: %+v", plan[0])
	res, err := u.Upload([]Choice{{Path: path, Action: ActionNew, FriendlyName: plan[0].FriendlyName}})
	if err != nil || res[0].Outcome != "uploaded" || res[0].Status != "draft" {
		t.Fatalf("results = %+v, %v", res, err)
	}
}
