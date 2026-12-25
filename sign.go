package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mikaelstaldal/web-ext-lite/internal/amo"
	"github.com/mikaelstaldal/web-ext-lite/internal/manifest"
	"github.com/mikaelstaldal/web-ext-lite/internal/xpi"
)

// uploadCacheFile, in the source directory, remembers the last upload and the version submitted from it, so
// that signing the same files again (after an approval timeout, say) does not upload or submit them again, but
// resumes waiting for that version. It is hidden, so it is never packaged.
const uploadCacheFile = ".amo-upload-uuid"

type uploadCache struct {
	UploadUUID string `json:"uploadUuid"`
	Channel    string `json:"channel"`
	Hash       string `json:"contentHash"`
	BaseURL    string `json:"baseUrl"`
	Account    string `json:"account"` // a hash of the API key
	AddonID    string `json:"addonId"`
	VersionID  int64  `json:"versionId,omitempty"`
	EditURL    string `json:"editUrl,omitempty"`
}

func (c *uploadCache) save(path string, log *logger) {
	data, _ := json.Marshal(c)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		log.warnf("cannot remember the upload: %v", err)
	}
}

func signCommand(ctx context.Context, env *environment, args []string) error {
	var opts commonOptions
	var apiKey, apiSecret, baseURL, proxy, channel, metadataFile, sourceCode string
	var apiKeyFile, apiSecretFile, apiCredentialsFile string
	var timeoutMS, approvalTimeoutMS int
	f := newFlags("sign")
	opts.register(f)
	f.String(&apiKey, "api-key", "", "KEY", "", "AMO API key (JWT issuer)")
	f.String(&apiSecret, "api-secret", "", "SECRET", "", "AMO API secret (JWT secret)")
	f.String(&apiKeyFile, "api-key-file", "", "FILE", "", "File containing the AMO API key; overrides --api-key")
	f.String(&apiSecretFile, "api-secret-file", "", "FILE", "", "File containing the AMO API secret; overrides --api-secret")
	f.String(&apiCredentialsFile, "api-credentials-file", "", "FILE", "",
		"File containing the API key on line 1 and secret on line 2; takes precedence at the same source")
	f.String(&baseURL, "amo-base-url", "", "URL", amo.DefaultBaseURL, "AMO API base URL")
	f.String(&proxy, "api-proxy", "", "URL", "", "Proxy for the AMO API; HTTPS_PROXY also works")
	f.String(&channel, "channel", "", "CHANNEL", "", "listed or unlisted (required)")
	f.Int(&timeoutMS, "timeout", "", "MS", 900000, "Milliseconds to wait for validation")
	f.Int(&approvalTimeoutMS, "approval-timeout", "", "MS", -1,
		"Milliseconds to wait for approval and signing; 0 does not wait (default --timeout)")
	f.String(&metadataFile, "amo-metadata", "", "FILE", "", "JSON file with extra submission fields, such as listing details")
	f.String(&sourceCode, "upload-source-code", "", "FILE", "", "Archive of the source code to attach to the version")
	if err := f.parse(env, args); err != nil {
		return err
	}
	explicit := make(map[string]bool)
	f.fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	combinedExplicit := explicit["api-credentials-file"] && apiCredentialsFile != ""
	if combinedExplicit {
		apiKeyFile, apiSecretFile = "", ""
	}
	if explicit["api-key"] && !explicit["api-key-file"] {
		apiKeyFile = ""
	}
	if explicit["api-secret"] && !explicit["api-secret-file"] {
		apiSecretFile = ""
	}
	for _, credential := range []struct {
		path   string
		value  *string
		option string
	}{
		{apiKeyFile, &apiKey, "--api-key-file"},
		{apiSecretFile, &apiSecret, "--api-secret-file"},
	} {
		if credential.path == "" || (apiCredentialsFile != "" &&
			(combinedExplicit || !explicit[strings.TrimPrefix(credential.option, "--")])) {
			continue
		}
		data, err := os.ReadFile(credential.path)
		if err != nil {
			return fmt.Errorf("%s: %w", credential.option, err)
		}
		*credential.value = strings.TrimSpace(string(data))
		if *credential.value == "" {
			return usageErrorf("%s: %s is empty", credential.option, credential.path)
		}
	}
	useCombinedKey := combinedExplicit || (!explicit["api-key"] && !explicit["api-key-file"])
	useCombinedSecret := combinedExplicit || (!explicit["api-secret"] && !explicit["api-secret-file"])
	if apiCredentialsFile != "" && (useCombinedKey || useCombinedSecret) {
		data, err := os.ReadFile(apiCredentialsFile)
		if err != nil {
			return fmt.Errorf("--api-credentials-file: %w", err)
		}
		// Accept Unix and Windows line endings and an optional final newline.
		lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n"), "\n")
		if len(lines) != 2 || strings.TrimSpace(lines[0]) == "" || strings.TrimSpace(lines[1]) == "" {
			return usageErrorf("--api-credentials-file: expected two non-empty lines (API key, then API secret)")
		}
		if useCombinedKey {
			apiKey = strings.TrimSpace(lines[0])
		}
		if useCombinedSecret {
			apiSecret = strings.TrimSpace(lines[1])
		}
	}
	if apiKey == "" || apiSecret == "" {
		return usageErrorf("--api-key and --api-secret are required (or credential file options or WEB_EXT_API_KEY and WEB_EXT_API_SECRET)")
	}
	if channel != "listed" && channel != "unlisted" {
		return usageErrorf("--channel must be listed or unlisted")
	}
	if approvalTimeoutMS < 0 {
		approvalTimeoutMS = timeoutMS
	}
	log := &logger{env: env, verbose: opts.verbose}

	m, err := manifest.Load(opts.sourceDir)
	if err != nil {
		return err
	}
	id := m.ID()
	if id == "" {
		return fmt.Errorf("the manifest has no add-on id in %s.id; it is needed for signing", m.GeckoPath())
	}
	var metadata map[string]any
	if metadataFile != "" {
		data, err := os.ReadFile(metadataFile)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, &metadata); err != nil {
			return fmt.Errorf("%s: invalid JSON: %w", metadataFile, err)
		}
	}
	if sourceCode != "" {
		if info, err := os.Stat(sourceCode); err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("the source code archive %s is not a file", sourceCode)
		}
	}

	client, err := amo.NewClient(baseURL, apiKey, apiSecret)
	if err != nil {
		return err
	}
	client.UserAgent = "web-ext-lite/" + getVersion()
	client.Logf = log.debugf
	if proxy != "" {
		pu, err := url.Parse(proxy)
		if err != nil || pu.Host == "" {
			return usageErrorf("invalid --api-proxy %q", proxy)
		}
		client.HTTP.Transport = &http.Transport{Proxy: http.ProxyURL(pu)}
	}

	tmp, err := os.MkdirTemp("", "web-ext-lite-sign-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	pkg, err := build(&opts, defaultFilenameTemplate, tmp, true, log)
	if err != nil {
		return err
	}
	hash, err := xpi.ContentHash(pkg)
	if err != nil {
		return err
	}

	cachePath := filepath.Join(opts.sourceDir, uploadCacheFile)
	var cache uploadCache
	if data, err := os.ReadFile(cachePath); err == nil {
		_ = json.Unmarshal(data, &cache)
	}
	current := uploadCache{Channel: channel, Hash: hash, BaseURL: client.BaseURL.String(),
		Account: fmt.Sprintf("%x", sha256.Sum256([]byte(apiKey)))[:16],
		AddonID: id}
	if cache.UploadUUID != "" && cache.Channel == current.Channel && cache.Hash == current.Hash &&
		cache.BaseURL == current.BaseURL && cache.Account == current.Account && cache.AddonID == current.AddonID {
		current = cache
		log.infof("Using the earlier upload %s of the same files", current.UploadUUID)
	} else {
		log.infof("Uploading %s to the %s channel...", filepath.Base(pkg), channel)
		if current.UploadUUID, err = client.UploadPackage(ctx, pkg, channel); err != nil {
			return err
		}
		log.infof("Waiting for validation...")
		if _, err := client.WaitForValidation(ctx, current.UploadUUID, time.Duration(timeoutMS)*time.Millisecond); err != nil {
			return err
		}
		current.save(cachePath, log)
	}

	// An upload can be submitted only once: after that, resume with the version it made.
	if current.VersionID == 0 {
		log.infof("Submitting version %s of %s...", m.String("version"), id)
		v, err := client.SubmitVersion(ctx, id, current.UploadUUID, metadata)
		if err != nil {
			return err
		}
		current.VersionID, current.EditURL = v.ID, v.EditURL
		current.save(cachePath, log)
		if sourceCode != "" {
			log.infof("Uploading the source code %s...", filepath.Base(sourceCode))
			if err := client.UploadSource(ctx, id, v.ID, sourceCode); err != nil {
				return err
			}
		}
	} else {
		log.infof("Version %d was already submitted from this upload", current.VersionID)
	}
	v := current
	if approvalTimeoutMS == 0 {
		log.infof("Not waiting for approval. When approved, the signed file can be downloaded from %s", v.EditURL)
		return nil
	}
	log.infof("Waiting for approval...")
	fileURL, err := client.WaitForSignedFile(ctx, id, v.VersionID, time.Duration(approvalTimeoutMS)*time.Millisecond)
	if err != nil {
		if v.EditURL != "" && !errors.Is(err, context.Canceled) {
			return fmt.Errorf("%w\nWhen approved, the signed file can be downloaded from %s", err, v.EditURL)
		}
		return err
	}
	if err := os.MkdirAll(opts.artifactsDir, 0o755); err != nil {
		return err
	}
	dest, err := client.Download(ctx, fileURL, opts.artifactsDir)
	if err != nil {
		return err
	}
	log.infof("Signed file: %s", dest)
	return nil
}
