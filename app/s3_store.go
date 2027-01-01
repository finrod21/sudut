package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type s3Config struct {
	Endpoint  string
	Bucket    string
	Prefix    string
	Region    string
	AccessKey string
	SecretKey string
	PathStyle bool
}

var (
	s3CfgOnce sync.Once
	s3CfgVal  *s3Config
	s3Client  = &http.Client{Timeout: 5 * time.Minute}
)

func loadS3Config() *s3Config {
	s3CfgOnce.Do(func() {
		ep := strings.TrimRight(strings.TrimSpace(os.Getenv("PORTAL_S3_ENDPOINT")), "/")
		bkt := strings.TrimSpace(os.Getenv("PORTAL_S3_BUCKET"))
		ak := strings.TrimSpace(os.Getenv("PORTAL_S3_ACCESS_KEY"))
		sk := strings.TrimSpace(os.Getenv("PORTAL_S3_SECRET_KEY"))
		if ep == "" || bkt == "" || ak == "" || sk == "" {
			return
		}
		if !strings.HasPrefix(ep, "http://") && !strings.HasPrefix(ep, "https://") {
			ep = "https://" + ep
		}
		reg := strings.TrimSpace(os.Getenv("PORTAL_S3_REGION"))
		if reg == "" {
			reg = "us-east-1"
		}
		pfx := strings.Trim(strings.TrimSpace(os.Getenv("PORTAL_S3_PREFIX")), "/")
		ps := true
		if raw := strings.ToLower(strings.TrimSpace(os.Getenv("PORTAL_S3_FORCE_PATH_STYLE"))); raw == "0" || raw == "false" {
			ps = false
		}
		s3CfgVal = &s3Config{
			Endpoint:  ep,
			Bucket:    bkt,
			Prefix:    pfx,
			Region:    reg,
			AccessKey: ak,
			SecretKey: sk,
			PathStyle: ps,
		}
	})
	return s3CfgVal
}

func resetS3ConfigForTest() {
	s3CfgOnce = sync.Once{}
	s3CfgVal = nil
}

func s3Enabled() bool {
	return loadS3Config() != nil
}

func (c *s3Config) objectKey(storedName string) string {
	base := filepath.Base(storedName)
	if c.Prefix == "" {
		return base
	}
	return c.Prefix + "/" + base
}

func s3EncodePath(p string) string {
	parts := strings.Split(p, "/")
	for i, seg := range parts {
		// RFC 3986 encoding matching AWS SigV4
		enc := url.QueryEscape(seg)
		enc = strings.ReplaceAll(enc, "+", "%20")
		enc = strings.ReplaceAll(enc, "%7E", "~")
		parts[i] = enc
	}
	return strings.Join(parts, "/")
}

func (c *s3Config) objectURL(key string) (string, string, error) {
	u, err := url.Parse(c.Endpoint)
	if err != nil {
		return "", "", err
	}
	encKey := s3EncodePath(strings.TrimLeft(key, "/"))
	var host, canonicalPath string
	if c.PathStyle {
		host = u.Host
		basePath := strings.TrimRight(u.Path, "/")
		canonicalPath = basePath + "/" + s3EncodePath(c.Bucket) + "/" + encKey
	} else {
		host = c.Bucket + "." + u.Host
		basePath := strings.TrimRight(u.Path, "/")
		canonicalPath = basePath + "/" + encKey
	}
	return u.Scheme + "://" + host + canonicalPath, host, nil
}

func hmacSHA256(key, data []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write(data)
	return m.Sum(nil)
}

func sha256Hex(data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:])
}

func (c *s3Config) signRequest(req *http.Request, host, payloadHash string, now time.Time) {
	amzDate := now.UTC().Format("20060102T150405Z")
	dateStamp := now.UTC().Format("20060102")
	req.Host = host
	req.Header.Set("Host", host)
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)

	// Canonical headers (lowercase, sorted)
	hdrKeys := []string{"host", "x-amz-content-sha256", "x-amz-date"}
	hdrVals := map[string]string{
		"host":                 host,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	if rng := req.Header.Get("Range"); rng != "" {
		hdrKeys = append(hdrKeys, "range")
		hdrVals["range"] = strings.TrimSpace(rng)
	}
	sort.Strings(hdrKeys)
	var canonHdrs strings.Builder
	for _, k := range hdrKeys {
		canonHdrs.WriteString(k)
		canonHdrs.WriteByte(':')
		canonHdrs.WriteString(hdrVals[k])
		canonHdrs.WriteByte('\n')
	}
	signedHdrs := strings.Join(hdrKeys, ";")

	// Canonical query string (sorted)
	q := req.URL.Query()
	var qKeys []string
	for k := range q {
		qKeys = append(qKeys, k)
	}
	sort.Strings(qKeys)
	var canonQuery []string
	for _, k := range qKeys {
		vals := q[k]
		sort.Strings(vals)
		ek := strings.ReplaceAll(url.QueryEscape(k), "+", "%20")
		for _, v := range vals {
			ev := strings.ReplaceAll(url.QueryEscape(v), "+", "%20")
			canonQuery = append(canonQuery, ek+"="+ev)
		}
	}

	canonURI := req.URL.EscapedPath()
	if canonURI == "" {
		canonURI = "/"
	}
	canonReq := strings.Join([]string{
		req.Method,
		canonURI,
		strings.Join(canonQuery, "&"),
		canonHdrs.String(),
		signedHdrs,
		payloadHash,
	}, "\n")

	scope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, c.Region)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		sha256Hex([]byte(canonReq)),
	}, "\n")

	kDate := hmacSHA256([]byte("AWS4"+c.SecretKey), []byte(dateStamp))
	kRegion := hmacSHA256(kDate, []byte(c.Region))
	kService := hmacSHA256(kRegion, []byte("s3"))
	kSigning := hmacSHA256(kService, []byte("aws4_request"))
	sig := hex.EncodeToString(hmacSHA256(kSigning, []byte(stringToSign)))

	req.Header.Set("Authorization", fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		c.AccessKey, scope, signedHdrs, sig,
	))
}

func (c *s3Config) putFile(storedName, localPath string) error {
	f, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	rawURL, host, err := c.objectURL(c.objectKey(storedName))
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPut, rawURL, f)
	if err != nil {
		return err
	}
	req.ContentLength = fi.Size()
	req.Header.Set("Content-Type", "application/octet-stream")
	c.signRequest(req, host, "UNSIGNED-PAYLOAD", time.Now())

	resp, err := s3Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("s3 PUT HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

func (c *s3Config) headObject(storedName string) (size int64, modTime time.Time, exists bool, err error) {
	rawURL, host, err := c.objectURL(c.objectKey(storedName))
	if err != nil {
		return 0, time.Time{}, false, err
	}
	req, err := http.NewRequest(http.MethodHead, rawURL, nil)
	if err != nil {
		return 0, time.Time{}, false, err
	}
	c.signRequest(req, host, sha256Hex(nil), time.Now())
	resp, err := s3Client.Do(req)
	if err != nil {
		return 0, time.Time{}, false, err
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return 0, time.Time{}, false, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, time.Time{}, false, fmt.Errorf("s3 HEAD HTTP %d", resp.StatusCode)
	}
	sz, _ := strconv.ParseInt(resp.Header.Get("Content-Length"), 10, 64)
	mt, _ := http.ParseTime(resp.Header.Get("Last-Modified"))
	return sz, mt, true, nil
}

func (c *s3Config) getRange(storedName string, start, endInclusive int64) ([]byte, error) {
	rawURL, host, err := c.objectURL(c.objectKey(storedName))
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	if endInclusive >= start && start >= 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, endInclusive))
	}
	c.signRequest(req, host, sha256Hex(nil), time.Now())
	resp, err := s3Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, os.ErrNotExist
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return nil, fmt.Errorf("s3 GET HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

func (c *s3Config) getAllStream(storedName string) (io.ReadCloser, int64, time.Time, error) {
	rawURL, host, err := c.objectURL(c.objectKey(storedName))
	if err != nil {
		return nil, 0, time.Time{}, err
	}
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, time.Time{}, err
	}
	c.signRequest(req, host, sha256Hex(nil), time.Now())
	resp, err := s3Client.Do(req)
	if err != nil {
		return nil, 0, time.Time{}, err
	}
	if resp.StatusCode == http.StatusNotFound {
		_ = resp.Body.Close()
		return nil, 0, time.Time{}, os.ErrNotExist
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		return nil, 0, time.Time{}, fmt.Errorf("s3 GET HTTP %d", resp.StatusCode)
	}
	sz, _ := strconv.ParseInt(resp.Header.Get("Content-Length"), 10, 64)
	mt, _ := http.ParseTime(resp.Header.Get("Last-Modified"))
	return resp.Body, sz, mt, nil
}

func (c *s3Config) deleteObject(storedName string) error {
	rawURL, host, err := c.objectURL(c.objectKey(storedName))
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodDelete, rawURL, nil)
	if err != nil {
		return err
	}
	c.signRequest(req, host, sha256Hex(nil), time.Now())
	resp, err := s3Client.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || (resp.StatusCode >= 200 && resp.StatusCode < 300) {
		return nil
	}
	return fmt.Errorf("s3 DELETE HTTP %d", resp.StatusCode)
}

// s3EncReadSeeker provides O(1)-RAM random-access decryption over SUDENC1 objects
// stored in S3/R2 using batched HTTP Range GETs (16 chunks = 1 MiB prefetch per call).
const s3PrefetchChunks = 16

type s3EncReadSeeker struct {
	cfg           *s3Config
	storedName    string
	gcm           interface{ Open(dst, nonce, ciphertext, additionalData []byte) ([]byte, error) }
	salt          []byte
	pfx           []byte
	plainSize     int64
	pos           int64
	cachedIdx     int64
	cachedBuf     []byte
	batchStartIdx int64
	batchEndIdx   int64
	batchRaw      []byte
}

func openS3EncMedia(cfg *s3Config, storedName string) (*s3EncReadSeeker, time.Time, error) {
	key := vaultKeyBytes()
	if key == nil {
		return nil, time.Time{}, errMediaVaultKey
	}
	_, mt, exists, err := cfg.headObject(storedName)
	if err != nil {
		return nil, time.Time{}, err
	}
	if !exists {
		return nil, time.Time{}, os.ErrNotExist
	}
	hdr, err := cfg.getRange(storedName, 0, mediaEncHeaderSize-1)
	if err != nil {
		return nil, time.Time{}, err
	}
	if len(hdr) < mediaEncHeaderSize || !bytes.Equal(hdr[0:8], mediaEncMagic) {
		return nil, time.Time{}, errors.New("s3 object is not SUDENC1 encrypted")
	}
	salt := append([]byte(nil), hdr[8:24]...)
	pfx := append([]byte(nil), hdr[24:32]...)
	plainSize := int64(uint64(hdr[32])<<56 | uint64(hdr[33])<<48 | uint64(hdr[34])<<40 | uint64(hdr[35])<<32 |
		uint64(hdr[36])<<24 | uint64(hdr[37])<<16 | uint64(hdr[38])<<8 | uint64(hdr[39]))
	gcm, err := deriveMediaGCM(key, salt)
	if err != nil {
		return nil, time.Time{}, err
	}
	return &s3EncReadSeeker{
		cfg:           cfg,
		storedName:    storedName,
		gcm:           gcm,
		salt:          salt,
		pfx:           pfx,
		plainSize:     plainSize,
		cachedIdx:     -1,
		batchStartIdx: -1,
		batchEndIdx:   -1,
	}, mt, nil
}

func (e *s3EncReadSeeker) Close() error { return nil }

func (e *s3EncReadSeeker) Seek(offset int64, whence int) (int64, error) {
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = e.pos + offset
	case io.SeekEnd:
		next = e.plainSize + offset
	default:
		return 0, errors.New("invalid whence")
	}
	if next < 0 {
		return 0, errors.New("negative position")
	}
	e.pos = next
	return next, nil
}

func (e *s3EncReadSeeker) totalChunks() int64 {
	if e.plainSize <= 0 {
		return 0
	}
	return (e.plainSize + mediaEncChunkSize - 1) / mediaEncChunkSize
}

func (e *s3EncReadSeeker) loadChunk(idx int64) error {
	if e.cachedIdx == idx {
		return nil
	}
	tc := e.totalChunks()
	if idx < 0 || idx >= tc {
		return io.EOF
	}
	startPlain := idx * mediaEncChunkSize
	expectPlain := e.plainSize - startPlain
	if expectPlain > mediaEncChunkSize {
		expectPlain = mediaEncChunkSize
	}
	expectDisk := expectPlain + mediaEncTagSize

	if idx < e.batchStartIdx || idx >= e.batchEndIdx {
		endIdx := idx + s3PrefetchChunks
		if endIdx > tc {
			endIdx = tc
		}
		lastIdx := endIdx - 1
		lastPlain := e.plainSize - lastIdx*mediaEncChunkSize
		if lastPlain > mediaEncChunkSize {
			lastPlain = mediaEncChunkSize
		}
		diskStart := int64(mediaEncHeaderSize) + idx*mediaEncDiskChunk
		diskEnd := int64(mediaEncHeaderSize) + lastIdx*mediaEncDiskChunk + lastPlain + mediaEncTagSize - 1
		raw, err := e.cfg.getRange(e.storedName, diskStart, diskEnd)
		if err != nil {
			return err
		}
		e.batchStartIdx = idx
		e.batchEndIdx = endIdx
		e.batchRaw = raw
	}
	relOff := (idx - e.batchStartIdx) * mediaEncDiskChunk
	if relOff+expectDisk > int64(len(e.batchRaw)) {
		return errMediaVaultKey
	}
	pt, err := e.gcm.Open(e.cachedBuf[:0], chunkNonce(e.pfx, uint64(idx)), e.batchRaw[relOff:relOff+expectDisk], chunkAAD(e.salt, uint64(idx)))
	if err != nil {
		return errMediaVaultKey
	}
	e.cachedBuf = pt
	e.cachedIdx = idx
	return nil
}

func (e *s3EncReadSeeker) Read(p []byte) (int, error) {
	if e.pos >= e.plainSize {
		return 0, io.EOF
	}
	idx := e.pos / mediaEncChunkSize
	off := int(e.pos % mediaEncChunkSize)
	if err := e.loadChunk(idx); err != nil {
		return 0, err
	}
	n := copy(p, e.cachedBuf[off:])
	e.pos += int64(n)
	return n, nil
}

// migrateUploadsToS3 idempotently encrypts (if needed) and uploads every file
// in uploadsDir to S3/R2 under PORTAL_S3_PREFIX, verifying remote size.
func migrateUploadsToS3(uploadsDir string, deleteLocal bool) (uploaded, skipped int, err error) {
	cfg := loadS3Config()
	if cfg == nil {
		return 0, 0, errors.New("PORTAL_S3_* not configured")
	}
	if !vaultEnabled() {
		return 0, 0, errors.New("PORTAL_VAULT_KEY required before migrating uploads to S3")
	}
	if _, _, err := encryptExistingUploads(uploadsDir); err != nil {
		return 0, 0, err
	}
	entries, err := os.ReadDir(uploadsDir)
	if err != nil {
		return 0, 0, err
	}
	for _, ent := range entries {
		if ent.IsDir() || strings.HasSuffix(ent.Name(), ".tmp") {
			continue
		}
		p := filepath.Join(uploadsDir, ent.Name())
		fi, err := os.Stat(p)
		if err != nil {
			return uploaded, skipped, err
		}
		remoteSize, _, exists, err := cfg.headObject(ent.Name())
		if err != nil {
			return uploaded, skipped, fmt.Errorf("head %s: %w", ent.Name(), err)
		}
		if exists && remoteSize == fi.Size() {
			skipped++
			if deleteLocal {
				_ = os.Remove(p)
			}
			continue
		}
		if err := cfg.putFile(ent.Name(), p); err != nil {
			return uploaded, skipped, fmt.Errorf("put %s: %w", ent.Name(), err)
		}
		remoteSize2, _, exists2, err := cfg.headObject(ent.Name())
		if err != nil || !exists2 || remoteSize2 != fi.Size() {
			return uploaded, skipped, fmt.Errorf("verify %s failed (exists=%v remote=%d local=%d)", ent.Name(), exists2, remoteSize2, fi.Size())
		}
		if deleteLocal {
			_ = os.Remove(p)
		}
		uploaded++
	}
	return uploaded, skipped, nil
}
