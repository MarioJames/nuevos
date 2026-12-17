package pack

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/MarioJames/nuevos/platform/public"
	"github.com/MarioJames/nuevos/server"
)

var githubNameRule = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// githubTarget is a GitHub address turned into a codeload download. folder is
// the part of the repository to keep, relative to its root, or a SKILL.md file
// to keep alone (file set, folder empty).
type githubTarget struct {
	codeload string
	folder   string
	file     string
}

func badAddress(message string) *server.Error { return server.Fail(400, "bad_address", message) }

func parseGitHub(u *url.URL) (*githubTarget, bool, error) {
	host := strings.ToLower(u.Hostname())
	if host != "github.com" && host != "www.github.com" {
		return nil, false, nil
	}
	rawPath := strings.Trim(u.EscapedPath(), "/")
	var rawSegs []string
	if rawPath != "" {
		rawSegs = strings.Split(rawPath, "/")
	}
	segs := make([]string, len(rawSegs))
	for i, raw := range rawSegs {
		v, err := url.PathUnescape(raw)
		if err != nil {
			return nil, true, badAddress("the GitHub address has an invalid path")
		}
		segs[i] = v
	}
	if len(segs) < 2 {
		return nil, true, badAddress("the GitHub address must name an owner and a repository")
	}
	owner := segs[0]
	repo := strings.TrimSuffix(segs[1], ".git")
	if !githubNameRule.MatchString(owner) || !githubNameRule.MatchString(repo) ||
		owner == "." || owner == ".." || repo == "." || repo == ".." {
		return nil, true, badAddress("the GitHub address has an invalid owner or repository name")
	}
	ref := "HEAD"
	target := &githubTarget{}
	if len(segs) > 2 {
		action := segs[2]
		if action != "tree" && action != "blob" {
			return nil, true, badAddress("the GitHub address must name a repository, a folder (/tree/<ref>/<path>) or a SKILL.md file (/blob/<ref>/…/SKILL.md)")
		}
		if len(segs) < 4 {
			return nil, true, badAddress("the GitHub address has no branch or tag name")
		}
		ref = segs[3]
		if strings.ContainsAny(ref, "/\\") {
			return nil, true, badAddress("a branch or tag name with a slash is not supported")
		}
		if ref == "" || ref == "." || ref == ".." {
			return nil, true, badAddress("the GitHub address has an invalid branch or tag name")
		}
		rest := segs[4:]
		for _, part := range rest {
			if part == "" || part == "." || part == ".." {
				return nil, true, badAddress("the GitHub address has an invalid path")
			}
		}
		switch action {
		case "tree":
			target.folder = strings.Join(rest, "/")
		case "blob":
			if len(rest) == 0 || rest[len(rest)-1] != "SKILL.md" {
				return nil, true, badAddress("only a SKILL.md file or a folder can be imported from GitHub")
			}
			target.file = strings.Join(rest, "/")
		}
	}
	target.codeload = "https://codeload.github.com/" + url.PathEscape(owner) + "/" +
		url.PathEscape(repo) + "/zip/" + url.PathEscape(ref)
	return target, true, nil
}

func download(ctx context.Context, allow []netip.Prefix, address string) ([]byte, error) {
	u, err := url.Parse(address)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.Hostname() == "" {
		return nil, badAddress("the address must be an https URL")
	}
	if u.User != nil {
		return nil, badAddress("the address must not contain user information")
	}
	transport := public.Transport(allow)
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Timeout:   30 * time.Second,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 5 {
				return errors.New("too many redirects")
			}
			if !strings.EqualFold(req.URL.Scheme, "https") {
				return errors.New("redirects must stay on https")
			}
			return nil
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, badAddress("the address is not valid: " + err.Error())
	}
	req.Header.Set("User-Agent", "nuevos")
	resp, err := client.Do(req)
	if err != nil {
		return nil, server.Fail(400, "download_failed", "could not download the address: "+err.Error())
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, server.Fail(400, "download_failed", fmt.Sprintf("the address returned HTTP %d", resp.StatusCode))
	}
	if resp.ContentLength > maxPackageBytes {
		return nil, tooLarge("the file at the address is larger than 20 MB")
	}
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxPackageBytes+1))
	if readErr != nil {
		return nil, server.Fail(400, "download_failed", "could not read the file at the address: "+readErr.Error())
	}
	if len(data) > maxPackageBytes {
		return nil, tooLarge("the file at the address is larger than 20 MB")
	}
	return data, nil
}

// Fetch downloads the package behind an https address: a zip archive, a
// SKILL.md, a GitHub repository or a folder in one.
func Fetch(ctx context.Context, allow []netip.Prefix, address string) (Files, error) {
	u, err := url.Parse(address)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.Hostname() == "" {
		return nil, badAddress("the address must be an https URL")
	}
	if u.User != nil {
		return nil, badAddress("the address must not contain user information")
	}
	target, github, parseErr := parseGitHub(u)
	if parseErr != nil {
		return nil, parseErr
	}
	downloadAddress := address
	if github {
		downloadAddress = target.codeload
	}
	data, err := download(ctx, allow, downloadAddress)
	if err != nil {
		return nil, err
	}
	if github {
		files, err := unzipZip(data)
		if err != nil {
			return nil, err
		}
		return keepGitHubPart(files, target), nil
	}
	if looksLikeZip(data) {
		return unzipZip(data)
	}
	if bytes.HasPrefix(bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))), []byte("---")) {
		return Files{"SKILL.md": data}, nil
	}
	return nil, badPlugin("the address must return a zip archive or a SKILL.md file")
}

// keepGitHubPart keeps the folder or file of a GitHub address, with the paths
// relative to it.
func keepGitHubPart(files Files, target *githubTarget) Files {
	out := Files{}
	if target.file != "" {
		folder := ""
		if i := strings.LastIndex(target.file, "/"); i >= 0 {
			folder = target.file[:i]
		}
		if folder == "" {
			if data, ok := files[target.file]; ok {
				out["SKILL.md"] = data
			}
			return out
		}
		for p, data := range files {
			if strings.HasPrefix(p, folder+"/") {
				out[strings.TrimPrefix(p, folder+"/")] = data
			}
		}
		return out
	}
	if target.folder == "" {
		return files
	}
	for p, data := range files {
		if strings.HasPrefix(p, target.folder+"/") {
			out[strings.TrimPrefix(p, target.folder+"/")] = data
		}
	}
	return out
}
