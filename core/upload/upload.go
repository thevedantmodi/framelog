package upload

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/thevedantmodi/framelog/core/config"
	"github.com/thevedantmodi/framelog/core/db"
	"github.com/thevedantmodi/framelog/core/hasher"
	"github.com/thevedantmodi/framelog/core/logging"
)

var (
	// ErrAlreadyRunning is returned when another plan or upload is in progress.
	ErrAlreadyRunning = errors.New("upload_already_running")
	// ErrOutsideWeb is returned for a path that is not under processed/web.
	ErrOutsideWeb = errors.New("outside_web_folder")
)

// Actions a caller can choose for a file.
const (
	ActionNew         = "new"
	ActionReplace     = "replace"
	ActionUploadAsNew = "upload_as_new"
	ActionSkip        = "skip"
)

// Uploader sends web exports to the site. It only ever runs when asked.
type Uploader struct {
	DB            *sql.DB
	Logger        *logging.Logger
	ProcessedPath string
	ExiftoolPath  string
	SecurityPath  string
	// URL returns the configured site address, "" when unset.
	URL func() string
	// HTTP is the client for every request; nil means one with a generous
	// timeout, since a single photo can take minutes on a slow line.
	HTTP *http.Client

	mu sync.Mutex
}

// PlanFile is what would happen to one export (the dry run).
type PlanFile struct {
	Path          string  `json:"path"`
	FriendlyName  string  `json:"friendly_name"`
	SuggestedName string  `json:"suggested_name"`
	Result        string  `json:"result"` // new | same_shot | name_taken | already_uploaded | unsupported
	Detail        string  `json:"detail"`
	HasLocation   bool    `json:"has_location"`
	HasDate       bool    `json:"has_date"`
	Matches       []Match `json:"matches"`
}

// Choice is one file to upload and what to do about it.
type Choice struct {
	Path         string `json:"path"`
	Action       string `json:"action"`
	FriendlyName string `json:"friendly_name"`
}

// FileResult is the outcome for one file.
type FileResult struct {
	Path         string `json:"path"`
	FriendlyName string `json:"friendly_name"`
	Outcome      string `json:"outcome"` // uploaded | skipped | failed
	Status       string `json:"status"`  // draft | published, "" unless uploaded
	Detail       string `json:"detail"`
}

func (u *Uploader) client() (*client, error) {
	raw := ""
	if u.URL != nil {
		raw = u.URL()
	}
	token := ReadToken(u.SecurityPath)
	if raw == "" || token == "" {
		return nil, ErrNotConfigured
	}
	base, err := ValidateURL(raw)
	if err != nil {
		return nil, ErrNotConfigured
	}
	h := u.HTTP
	if h == nil {
		h = &http.Client{
			Timeout: 15 * time.Minute,
			// A redirect could carry the token elsewhere, or drop the body.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	return &client{base: base, token: token, http: h}, nil
}

// webFile resolves path and requires it to be inside processed/web, links
// followed, so an upload can't be aimed at any other file on the disk.
func (u *Uploader) webFile(path string) (string, error) {
	root, err := filepath.EvalSymlinks(filepath.Join(u.ProcessedPath, config.WebExportDir))
	if err != nil {
		return "", ErrOutsideWeb
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrOutsideWeb, err)
	}
	if real != root && !strings.HasPrefix(real, root+string(filepath.Separator)) {
		return "", ErrOutsideWeb
	}
	return real, nil
}

// expand turns files and folders under processed/web into a sorted file list.
func (u *Uploader) expand(paths []string) ([]string, error) {
	seen := map[string]bool{}
	for _, p := range paths {
		real, err := u.webFile(p)
		if err != nil {
			return nil, err
		}
		err = filepath.WalkDir(real, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Type().IsRegular() && !strings.HasPrefix(d.Name(), ".") {
				seen[path] = true
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	files := make([]string, 0, len(seen))
	for f := range seen {
		files = append(files, f)
	}
	sort.Strings(files)
	return files, nil
}

// unsupported is why a file can't be sent at all, or "".
func unsupported(path string) string {
	if contentTypes[strings.ToLower(filepath.Ext(path))] == "" {
		return "only JPEG, PNG and HEIC can be uploaded"
	}
	info, err := os.Stat(path)
	switch {
	case err != nil:
		return err.Error()
	case info.Size() == 0:
		return "the file is empty"
	case info.Size() > maxBytes:
		return "over 250 MB"
	case slugify(filepath.Base(path)) == "":
		return "the filename has no letters or digits to make a link from"
	}
	return ""
}

// Plan reports what uploading paths would do. Nothing is sent but the names.
func (u *Uploader) Plan(paths []string) ([]PlanFile, error) {
	if !u.mu.TryLock() {
		return nil, ErrAlreadyRunning
	}
	defer u.mu.Unlock()

	c, err := u.client()
	if err != nil {
		return nil, err
	}
	files, err := u.expand(paths)
	if err != nil {
		return nil, err
	}

	plan := make([]PlanFile, 0, len(files))
	var ask []int // indexes into plan of the files to put to the site
	taken := map[string]bool{}
	for _, path := range files {
		f := PlanFile{Path: path, Result: "unsupported", Matches: []Match{}, Detail: unsupported(path)}
		if f.Detail == "" {
			meta, err := u.readMetadata(path)
			if err != nil {
				f.Detail = err.Error()
			} else {
				// Two files would otherwise ask for the same link.
				base := linkName(meta.title, path)
				name := base
				for i := 2; taken[name]; i++ {
					suffix := fmt.Sprintf("-%d", i)
					name = strings.TrimRight(base[:min(len(base), maxSlug-len(suffix))], "-") + suffix
				}
				taken[name] = true
				f.FriendlyName, f.HasDate, f.HasLocation = name, meta.hasDate, meta.hasLocation
				ask = append(ask, len(plan))
			}
		}
		plan = append(plan, f)
	}

	for start := 0; start < len(ask); start += maxCheckFiles {
		batch := ask[start:min(start+maxCheckFiles, len(ask))]
		req := checkRequest{ProtocolVersion: protocolVersion}
		for _, i := range batch {
			req.Files = append(req.Files, checkFile{plan[i].FriendlyName, filepath.Base(plan[i].Path)})
		}
		var res checkResponse
		if err := c.post("/api/upload/check", req, &res); err != nil {
			return nil, err
		}
		if len(res.Files) != len(batch) {
			return nil, fmt.Errorf("upload: the site answered for %d of %d files", len(res.Files), len(batch))
		}
		for n, i := range batch {
			r := res.Files[n]
			plan[i].Result, plan[i].SuggestedName = r.Result, r.SuggestedName
			if r.Matches != nil {
				plan[i].Matches = r.Matches
			}
			// The local record only counts while the site still has the photo.
			if r.Result != ActionNew {
				sum, err := hasher.HashFile(plan[i].Path)
				if err != nil {
					return nil, err
				}
				done, err := db.Uploaded(u.DB, sum)
				if err != nil {
					return nil, err
				}
				if done {
					plan[i].Result = "already_uploaded"
				}
			}
		}
	}
	return plan, nil
}

// Upload sends each chosen file. The site keeps it as a draft unless the file is
// complete enough to publish. A problem with one file is recorded
// and the rest go on; a problem with the site or token ends the run.
func (u *Uploader) Upload(choices []Choice) ([]FileResult, error) {
	if !u.mu.TryLock() {
		return nil, ErrAlreadyRunning
	}
	defer u.mu.Unlock()

	c, err := u.client()
	if err != nil {
		return nil, err
	}
	results := make([]FileResult, 0, len(choices))
	for _, choice := range choices {
		r := FileResult{Path: choice.Path, FriendlyName: choice.FriendlyName}
		if choice.Action == ActionSkip {
			r.Outcome = "skipped"
			results = append(results, r)
			continue
		}
		status, err := u.send(c, choice, &r.FriendlyName)
		var refused *apiError
		switch {
		case err == nil:
			r.Outcome, r.Status = "uploaded", status
			u.Logger.Log(logging.PrefixUpload, fmt.Sprintf("uploaded %s as %s (%s)", filepath.Base(choice.Path), r.FriendlyName, status))
		case errors.Is(err, ErrUnauthorized), errors.Is(err, ErrUnreachable):
			u.Logger.Log(logging.PrefixUpload, fmt.Sprintf("stopped at %s: %v", filepath.Base(choice.Path), err))
			return results, err
		case errors.As(err, &refused) && (refused.code == "exists" || refused.code == "same_shot"):
			r.Outcome, r.Detail = "skipped", "already posted or the name is taken: check again and choose"
		default:
			r.Outcome, r.Detail = "failed", err.Error()
			u.Logger.Log(logging.PrefixUpload, fmt.Sprintf("FAILED %s: %v", filepath.Base(choice.Path), err))
		}
		results = append(results, r)
	}
	return results, nil
}

func (u *Uploader) send(c *client, choice Choice, name *string) (string, error) {
	path, err := u.webFile(choice.Path)
	if err != nil {
		return "", err
	}
	if why := unsupported(path); why != "" {
		return "", errors.New(why)
	}
	if *name == "" {
		meta, err := u.readMetadata(path)
		if err != nil {
			return "", err
		}
		*name = linkName(meta.title, path)
	}

	ifExists, ifSameShot := failIfExists, failIfExists
	switch choice.Action {
	case "", ActionNew:
	case ActionReplace:
		ifExists, ifSameShot = replace, allow
	case ActionUploadAsNew:
		ifSameShot = allow
	default:
		return "", fmt.Errorf("unknown action %q", choice.Action)
	}
	// Replacing may name an older photo whose link isn't a slug.
	if ifExists != replace && (!slugRE.MatchString(*name) || len(*name) > maxSlug) {
		return "", fmt.Errorf("%q is not a valid link name", *name)
	}

	sum, err := hasher.HashFile(path)
	if err != nil {
		return "", err
	}
	send, cleanup, err := u.prepareCopy(path)
	if err != nil {
		return "", err
	}
	defer cleanup()
	info, err := os.Stat(send)
	if err != nil {
		return "", err
	}

	contentType := contentTypes[strings.ToLower(filepath.Ext(path))]
	original := filepath.Base(path)
	var prep prepareResponse
	if err := c.post("/api/upload", prepareRequest{
		ProtocolVersion: protocolVersion, FriendlyName: *name, OriginalName: original,
		ContentType: contentType, Size: info.Size(), IfExists: ifExists, IfSameShot: ifSameShot,
	}, &prep); err != nil {
		return "", err
	}
	if err := c.put(prep.UploadURL, send, contentType); err != nil {
		return "", err
	}
	// Caption, alt text and location are left empty: the site reads them from
	// the file, or keeps what a replaced photo already has.
	var done processResponse
	if err := c.post("/api/admin/process", processRequest{
		ProtocolVersion: protocolVersion, Key: prep.Key, FriendlyName: *name, OriginalName: original,
		IfExists: ifExists, IfSameShot: ifSameShot,
	}, &done); err != nil {
		return "", err
	}
	if err := db.RecordUpload(u.DB, sum, *name, time.Now().UTC().Format(time.RFC3339)); err != nil {
		u.Logger.Log(logging.PrefixUpload, fmt.Sprintf("WARN could not record upload of %s: %v", original, err))
	}
	return done.Status, nil
}
