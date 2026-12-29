// Package upload sends web exports to Photo Maps as drafts. The wire shapes are
// Photo Maps' upload protocol (its docs/UPLOAD_PROTOCOL.md); the fixtures in
// testdata/contract/ are copies of its contract/upload/ and the tests hold these
// types to them.
package upload

import (
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

const protocolVersion = 1

const (
	maxBytes      = 250 * 1024 * 1024
	maxSlug       = 80
	maxCheckFiles = 100
)

// Choices for prepare and process.
const (
	failIfExists = "fail"
	replace      = "replace"
	allow        = "allow"
)

type checkFile struct {
	FriendlyName string `json:"friendly_name"`
	OriginalName string `json:"original_name"`
}

type checkRequest struct {
	ProtocolVersion int         `json:"protocol_version"`
	Files           []checkFile `json:"files"`
}

// Match is a posted photo that a file collides with.
type Match struct {
	FriendlyName string  `json:"friendly_name"`
	Status       string  `json:"status"`
	Caption      *string `json:"caption"`
	ThumbURL     string  `json:"thumb_url"`
}

type checkResult struct {
	FriendlyName  string  `json:"friendly_name"`
	Result        string  `json:"result"`
	SuggestedName string  `json:"suggested_name"`
	Matches       []Match `json:"matches"`
}

type checkResponse struct {
	OK    bool          `json:"ok"`
	Files []checkResult `json:"files"`
}

type prepareRequest struct {
	ProtocolVersion int    `json:"protocol_version"`
	FriendlyName    string `json:"friendly_name"`
	OriginalName    string `json:"original_name"`
	ContentType     string `json:"content_type"`
	Size            int64  `json:"size"`
	IfExists        string `json:"if_exists"`
	IfSameShot      string `json:"if_same_shot"`
}

type prepareResponse struct {
	UploadURL string `json:"upload_url"`
	Key       string `json:"key"`
	ExpiresIn int    `json:"expires_in"`
}

type processRequest struct {
	ProtocolVersion int      `json:"protocol_version"`
	Key             string   `json:"key"`
	FriendlyName    string   `json:"friendly_name"`
	OriginalName    string   `json:"original_name"`
	Caption         string   `json:"caption"`
	AltText         *string  `json:"alt_text"`
	Lat             *float64 `json:"lat"`
	Lon             *float64 `json:"lon"`
	GPSCleared      bool     `json:"gps_cleared"`
	Date            *string  `json:"date"`
	IfExists        string   `json:"if_exists"`
	IfSameShot      string   `json:"if_same_shot"`
	Publish         bool     `json:"publish"`
}

type processResponse struct {
	OK           bool     `json:"ok"`
	FriendlyName string   `json:"friendly_name"`
	Status       string   `json:"status"`
	Lat          *float64 `json:"lat"`
	Lon          *float64 `json:"lon"`
}

type errorResponse struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error"`
	Message string `json:"message"`
}

var contentTypes = map[string]string{
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png",
	".heic": "image/heic", ".heif": "image/heic", ".hif": "image/heic",
}

var (
	nonSlug = regexp.MustCompile(`[^a-z0-9]+`)
	slugRE  = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	// An export keeps the library's hash8; a re-export adds "-2".
	exportHashRE = regexp.MustCompile(`(?i)_([0-9a-f]{8})(-[0-9]+)?\.[^.]+$`)
)

// slugify matches slugify in Photo Maps' uploadContract.ts.
func slugify(name string) string {
	return slugifyText(strings.TrimSuffix(name, filepath.Ext(name)))
}

// linkName is the slug for an export: from its title, else its filename.
func linkName(title, path string) string {
	if s := slugifyText(title); s != "" {
		return s
	}
	return slugify(filepath.Base(path))
}

// slugifyText matches the site's: accented letters keep their base letter.
func slugifyText(text string) string {
	text = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.M, r) {
			return -1
		}
		return r
	}, norm.NFKD.String(text))
	s := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(text), "-"), "-")
	if len(s) > maxSlug {
		s = strings.TrimRight(s[:maxSlug], "-")
	}
	return s
}

func exportHash(name string) string {
	if m := exportHashRE.FindStringSubmatch(name); m != nil {
		return strings.ToLower(m[1])
	}
	return ""
}
