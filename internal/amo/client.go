package amo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// DefaultBaseURL is the API of addons.mozilla.org.
const DefaultBaseURL = "https://addons.mozilla.org/api/v5/"

// Client calls the AMO API.
type Client struct {
	// BaseURL is the API root, such as DefaultBaseURL.
	BaseURL *url.URL
	APIKey  string
	// APISecret signs the request tokens.
	APISecret string
	HTTP      *http.Client
	UserAgent string
	// PollInterval is the time between status checks.
	PollInterval time.Duration
	// Logf receives progress messages.
	Logf func(format string, args ...any)
	// Now returns the current time; nil means time.Now.
	Now func() time.Time
}

// NewClient makes a client for the API at baseURL.
func NewClient(baseURL, apiKey, apiSecret string) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("invalid AMO API base URL %q", baseURL)
	}
	if !strings.HasSuffix(u.Path, "/") {
		u.Path += "/"
	}
	return &Client{
		BaseURL:      u,
		APIKey:       apiKey,
		APISecret:    apiSecret,
		HTTP:         &http.Client{Timeout: 5 * time.Minute},
		UserAgent:    "web-ext-lite",
		PollInterval: 2 * time.Second,
	}, nil
}

func (c *Client) logf(format string, args ...any) {
	if c.Logf != nil {
		c.Logf(format, args...)
	}
}

// APIError is an error response from AMO.
type APIError struct {
	Method, URL string
	Status      int
	Body        string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%s %s: %d %s\n%s", e.Method, e.URL, e.Status, http.StatusText(e.Status), e.Body)
}

func (c *Client) endpoint(p string) string {
	return c.BaseURL.JoinPath("addons", p).String() + "/"
}

func (c *Client) do(ctx context.Context, method, rawURL string, body io.Reader, contentType string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.UserAgent)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	// The token goes only to the API's own host.
	if req.URL.Host != c.BaseURL.Host || req.URL.Scheme != c.BaseURL.Scheme {
		return c.HTTP.Do(req)
	}
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	token, err := Token(c.APIKey, c.APISecret, now())
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "JWT "+token)
	return c.HTTP.Do(req)
}

// doJSON makes a request and decodes a JSON response into out, failing on a status other than 2xx.
func (c *Client) doJSON(ctx context.Context, method, rawURL string, body io.Reader, contentType string, out any) error {
	resp, err := c.do(ctx, method, rawURL, body, contentType)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &APIError{Method: method, URL: rawURL, Status: resp.StatusCode, Body: prettyJSON(data)}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%s %s: invalid response: %w", method, rawURL, err)
	}
	return nil
}

func prettyJSON(data []byte) string {
	var b bytes.Buffer
	if json.Indent(&b, data, "", "  ") == nil {
		return b.String()
	}
	return string(data)
}

// multipartBody builds a multipart form with string fields and files (field name to path).
func multipartBody(fields map[string]string, files map[string]string) (*bytes.Buffer, string, error) {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			return nil, "", err
		}
	}
	for field, p := range files {
		f, err := os.Open(p)
		if err != nil {
			return nil, "", err
		}
		part, err := w.CreateFormFile(field, filepath.Base(p))
		if err == nil {
			_, err = io.Copy(part, f)
		}
		_ = f.Close()
		if err != nil {
			return nil, "", err
		}
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return &b, w.FormDataContentType(), nil
}

// Upload is the state of an uploaded package.
type Upload struct {
	UUID       string          `json:"uuid"`
	Processed  bool            `json:"processed"`
	Valid      bool            `json:"valid"`
	Validation json.RawMessage `json:"validation"`
}

// UploadPackage uploads a .zip or .xpi for the given channel ("listed" or "unlisted") and returns its UUID.
func (c *Client) UploadPackage(ctx context.Context, pkgPath, channel string) (string, error) {
	body, ct, err := multipartBody(map[string]string{"channel": channel}, map[string]string{"upload": pkgPath})
	if err != nil {
		return "", err
	}
	var u Upload
	if err := c.doJSON(ctx, http.MethodPost, c.endpoint("upload"), body, ct, &u); err != nil {
		return "", fmt.Errorf("upload failed: %w", err)
	}
	if u.UUID == "" {
		return "", errors.New("upload failed: no uuid in the response")
	}
	return u.UUID, nil
}

// poll calls check every PollInterval until it returns true or an error, or until timeout. check must use the
// context it is given for its requests, so that the timeout also ends a request in progress.
func (c *Client) poll(parent context.Context, timeout time.Duration, what string,
	check func(ctx context.Context) (bool, error)) error {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	for {
		done, err := check(ctx)
		if err == nil && ctx.Err() != nil {
			err = ctx.Err() // a reply that came after the deadline does not count
		}
		if err != nil {
			if parent.Err() != nil {
				return parent.Err()
			}
			if ctx.Err() != nil {
				return fmt.Errorf("%s: timed out after %s", what, timeout)
			}
			return err
		}
		if done {
			return nil
		}
		select {
		case <-ctx.Done():
			if parent.Err() != nil {
				return parent.Err()
			}
			return fmt.Errorf("%s: timed out after %s", what, timeout)
		case <-time.After(c.PollInterval):
		}
	}
}

// WaitForValidation waits until an upload is validated, and fails if it is not valid.
func (c *Client) WaitForValidation(ctx context.Context, uuid string, timeout time.Duration) (*Upload, error) {
	var u Upload
	err := c.poll(ctx, timeout, "validation", func(ctx context.Context) (bool, error) {
		u = Upload{}
		if err := c.doJSON(ctx, http.MethodGet, c.endpoint("upload/"+url.PathEscape(uuid)), nil, "", &u); err != nil {
			return false, err
		}
		if !u.Processed {
			return false, nil
		}
		if !u.Valid {
			return false, fmt.Errorf("validation failed:\n%s", prettyJSON(u.Validation))
		}
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// Version is a version of an add-on.
type Version struct {
	ID      int64  `json:"id"`
	Version string `json:"version"`
	EditURL string `json:"edit_url"`
	File    *struct {
		Status string `json:"status"`
		URL    string `json:"url"`
	} `json:"file"`
}

// SubmitVersion creates the add-on with the given id, or a new version of it, from an upload. metadata holds
// optional extra fields for the request, such as listing details; its "version" object is merged with the
// upload.
func (c *Client) SubmitVersion(ctx context.Context, addonID, uploadUUID string, metadata map[string]any) (*Version, error) {
	req := map[string]any{}
	for k, v := range metadata {
		req[k] = v
	}
	version := map[string]any{}
	if mv, ok := metadata["version"].(map[string]any); ok {
		for k, v := range mv {
			version[k] = v
		}
	}
	version["upload"] = uploadUUID
	req["version"] = version
	data, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Version Version `json:"version"`
	}
	err = c.doJSON(ctx, http.MethodPut, c.endpoint("addon/"+url.PathEscape(addonID)), bytes.NewReader(data),
		"application/json", &resp)
	if err != nil {
		return nil, fmt.Errorf("submission failed: %w", err)
	}
	if resp.Version.ID == 0 {
		return nil, errors.New("submission failed: no version id in the response")
	}
	return &resp.Version, nil
}

// UploadSource attaches a source code archive to a version.
func (c *Client) UploadSource(ctx context.Context, addonID string, versionID int64, sourcePath string) error {
	body, ct, err := multipartBody(nil, map[string]string{"source": sourcePath})
	if err != nil {
		return err
	}
	u := c.endpoint(fmt.Sprintf("addon/%s/versions/%d", url.PathEscape(addonID), versionID))
	if err := c.doJSON(ctx, http.MethodPatch, u, body, ct, nil); err != nil {
		return fmt.Errorf("uploading the source code failed: %w", err)
	}
	return nil
}

// WaitForSignedFile waits until a version is signed and returns the URL of its file.
func (c *Client) WaitForSignedFile(ctx context.Context, addonID string, versionID int64, timeout time.Duration) (string, error) {
	u := c.endpoint(fmt.Sprintf("addon/%s/versions/%d", url.PathEscape(addonID), versionID))
	var fileURL string
	err := c.poll(ctx, timeout, "approval", func(ctx context.Context) (bool, error) {
		var v Version
		if err := c.doJSON(ctx, http.MethodGet, u, nil, "", &v); err != nil {
			return false, err
		}
		if v.File != nil && v.File.Status == "public" && v.File.URL != "" {
			fileURL = v.File.URL
			return true, nil
		}
		return false, nil
	})
	return fileURL, err
}

// Download saves a signed file into dir and returns its path. The name is the last part of the URL path.
func (c *Client) Download(ctx context.Context, fileURL, dir string) (string, error) {
	u, err := url.Parse(fileURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return "", fmt.Errorf("invalid file URL %q", fileURL)
	}
	name := path.Base(u.Path)
	if name == "" || name == "." || name == "/" || strings.ContainsAny(name, `\`) {
		return "", fmt.Errorf("cannot name the file from %s", fileURL)
	}
	resp, err := c.do(ctx, http.MethodGet, fileURL, nil, "")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("downloading %s: %s", fileURL, resp.Status)
	}
	dest := filepath.Join(dir, name)
	tmp, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return "", err
	}
	_, err = io.Copy(tmp, resp.Body)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), dest)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return "", fmt.Errorf("downloading %s: %w", fileURL, err)
	}
	return dest, nil
}
