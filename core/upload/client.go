package upload

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
)

// Errors that end a whole run. Their strings are the wire error codes.
var (
	ErrNotConfigured = errors.New("upload_not_configured")
	ErrUnauthorized  = errors.New("upload_unauthorized")
	ErrUnreachable   = errors.New("upload_unreachable")
)

// apiError is a refusal from the site.
type apiError struct{ code, message string }

func (e *apiError) Error() string { return e.message }

type client struct {
	base  string
	token string
	http  *http.Client
}

// ValidateURL accepts the site's address: https, or http on this machine only,
// since every request carries the token.
func ValidateURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
		return "", fmt.Errorf("not a site address: %q", raw)
	}
	local := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return "", fmt.Errorf("the site address must use https: %q", raw)
	}
	return u.String(), nil
}

func (c *client) post(path string, body, out any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, c.base+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	defer res.Body.Close()
	reply, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	// The proxy's 401 is plain text, so the status is checked before the body.
	if res.StatusCode == http.StatusUnauthorized {
		return ErrUnauthorized
	}
	if res.StatusCode != http.StatusOK {
		var e errorResponse
		if json.Unmarshal(reply, &e) != nil || e.Error == "" {
			return &apiError{"", fmt.Sprintf("the site answered %d", res.StatusCode)}
		}
		if e.Error == "unsupported_version" {
			e.Message = "the site needs a newer Framelog"
		}
		return &apiError{e.Error, e.Message}
	}
	if err := json.Unmarshal(reply, out); err != nil {
		return &apiError{"", "the site's answer was not understood"}
	}
	return nil
}

// put streams the file to the presigned URL. The token is not sent there.
func (c *client) put(uploadURL, path, contentType string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPut, uploadURL, f)
	if err != nil {
		return err
	}
	req.ContentLength = info.Size()
	req.Header.Set("Content-Type", contentType)
	res, err := c.http.Do(req)
	if err != nil {
		// The URL carries a signature: keep it out of the log.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return &apiError{"", fmt.Sprintf("storage answered %d", res.StatusCode)}
	}
	return nil
}
