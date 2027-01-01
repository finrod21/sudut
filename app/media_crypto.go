package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// On-disk chunked AES-256-GCM format ("SUDENC1\x00"):
//   [0..7]   magic ("SUDENC1\x00")
//   [8..23]  per-file random salt (16 bytes) -> fileKey = SHA256(masterKey || salt)
//   [24..31] random nonce prefix (8 bytes) -> nonce = prefix(8) || uint32be(chunkIdx)
//   [32..39] plaintext size (uint64be)
//   [40..]   consecutive GCM-sealed chunks of <= 64 KiB plaintext (+16 byte tag each)
//            AAD = magic(8) || salt(16) || uint64be(chunkIdx)
const (
	mediaEncChunkSize  = 64 * 1024
	mediaEncSaltSize   = 16
	mediaEncNoncePfx   = 8
	mediaEncHeaderSize = 8 + mediaEncSaltSize + mediaEncNoncePfx + 8 // 40 bytes
	mediaEncTagSize    = 16
	mediaEncDiskChunk  = mediaEncChunkSize + mediaEncTagSize
)

var mediaEncMagic = []byte("SUDENC1\x00")

var errMediaVaultKey = errors.New("media vault key missing or invalid")

func deriveMediaGCM(masterKey, salt []byte) (cipher.AEAD, error) {
	h := sha256.New()
	h.Write(masterKey)
	h.Write(salt)
	key := h.Sum(nil)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func chunkAAD(salt []byte, idx uint64) []byte {
	aad := make([]byte, 8+mediaEncSaltSize+8)
	copy(aad[0:8], mediaEncMagic)
	copy(aad[8:24], salt)
	binary.BigEndian.PutUint64(aad[24:32], idx)
	return aad
}

func chunkNonce(pfx []byte, idx uint64) []byte {
	nonce := make([]byte, 12)
	copy(nonce[0:8], pfx)
	binary.BigEndian.PutUint32(nonce[8:12], uint32(idx))
	return nonce
}

func isMediaFileEncrypted(diskPath string) (bool, error) {
	f, err := os.Open(diskPath)
	if err != nil {
		return false, err
	}
	defer f.Close()
	hdr := make([]byte, 8)
	n, err := io.ReadFull(f, hdr)
	if err == io.EOF || err == io.ErrUnexpectedEOF || n < 8 {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return bytes.Equal(hdr, mediaEncMagic), nil
}

// saveUploadedStream streams src to dstPath up to maxBytes, sniffing MIME from
// the first 512 bytes in memory. If PORTAL_VAULT_KEY is set, ZERO plaintext
// bytes ever touch disk (chunked AES-256-GCM). If hasher != nil, it hashes
// the plaintext bytes as they flow through.
// removeUploadedBlob removes a stored upload from local disk and S3 (if enabled),
// used to roll back failed/rejected uploads cleanly without leaving S3 orphans.
func removeUploadedBlob(dstPath string) {
	_ = os.Remove(dstPath)
	if cfg := loadS3Config(); cfg != nil {
		_ = cfg.deleteObject(filepath.Base(dstPath))
	}
}

func saveUploadedStream(dstPath string, src io.Reader, maxBytes int64, hasher hash.Hash) (int64, string, error) {
	s3Cfg := loadS3Config()
	if s3Cfg != nil && vaultKeyBytes() == nil {
		return 0, "", errors.New("PORTAL_VAULT_KEY is required when PORTAL_S3_* is enabled")
	}
	total, mimeType, err := saveStreamLocal(dstPath, src, maxBytes, hasher)
	if err != nil || total > maxBytes {
		return total, mimeType, err
	}
	if s3Cfg != nil {
		if err := s3Cfg.putFile(filepath.Base(dstPath), dstPath); err != nil {
			_ = os.Remove(dstPath)
			return 0, "", err
		}
		_ = os.Remove(dstPath)
	}
	return total, mimeType, nil
}

func saveStreamLocal(dstPath string, src io.Reader, maxBytes int64, hasher hash.Hash) (int64, string, error) {
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return 0, "", err
	}
	cleanup := func(e error) (int64, string, error) {
		_ = dst.Close()
		_ = os.Remove(dstPath)
		return 0, "", e
	}

	limited := io.LimitReader(src, maxBytes+1)
	if hasher != nil {
		limited = io.TeeReader(limited, hasher)
	}

	// Sniff first 512 bytes in memory for accurate MIME detection without disk plaintext.
	sniffBuf := make([]byte, 512)
	sn, sniffErr := io.ReadFull(limited, sniffBuf)
	if sniffErr != nil && sniffErr != io.EOF && sniffErr != io.ErrUnexpectedEOF {
		return cleanup(sniffErr)
	}
	sniffBuf = sniffBuf[:sn]
	mimeType := "application/octet-stream"
	if sn > 0 {
		mimeType = http.DetectContentType(sniffBuf)
	}

	reader := io.MultiReader(bytes.NewReader(sniffBuf), limited)
	key := vaultKeyBytes()
	if key == nil {
		n, err := io.Copy(dst, reader)
		if err != nil {
			return cleanup(err)
		}
		if err := dst.Close(); err != nil {
			_ = os.Remove(dstPath)
			return 0, "", err
		}
		return n, mimeType, nil
	}

	salt := make([]byte, mediaEncSaltSize)
	pfx := make([]byte, mediaEncNoncePfx)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return cleanup(err)
	}
	if _, err := io.ReadFull(rand.Reader, pfx); err != nil {
		return cleanup(err)
	}
	gcm, err := deriveMediaGCM(key, salt)
	if err != nil {
		return cleanup(err)
	}
	hdr := make([]byte, mediaEncHeaderSize)
	copy(hdr[0:8], mediaEncMagic)
	copy(hdr[8:24], salt)
	copy(hdr[24:32], pfx)
	if _, err := dst.Write(hdr); err != nil {
		return cleanup(err)
	}

	buf := make([]byte, mediaEncChunkSize)
	var total int64
	var idx uint64
	for {
		n, rerr := io.ReadFull(reader, buf)
		if n > 0 {
			total += int64(n)
			if total > maxBytes {
				// Return total > maxBytes so caller reports size-limit error cleanly.
				_ = dst.Close()
				_ = os.Remove(dstPath)
				return total, mimeType, nil
			}
			ct := gcm.Seal(nil, chunkNonce(pfx, idx), buf[:n], chunkAAD(salt, idx))
			if _, werr := dst.Write(ct); werr != nil {
				return cleanup(werr)
			}
			idx++
		}
		if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
			break
		}
		if rerr != nil {
			return cleanup(rerr)
		}
	}

	// Patch exact plaintext length into header bytes [32..39].
	var sizeBuf [8]byte
	binary.BigEndian.PutUint64(sizeBuf[:], uint64(total))
	if _, err := dst.WriteAt(sizeBuf[:], 32); err != nil {
		return cleanup(err)
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(dstPath)
		return 0, "", err
	}
	return total, mimeType, nil
}

// encMediaReadSeeker provides O(1)-RAM random-access decryption over SUDENC1 files
// so http.ServeContent handles Range video/audio seeking natively.
type encMediaReadSeeker struct {
	f         *os.File
	gcm       cipher.AEAD
	salt      []byte
	pfx       []byte
	plainSize int64
	pos       int64
	cachedIdx int64
	cachedBuf []byte
	rawBuf    []byte
}

func openEncMediaFile(diskPath string) (*encMediaReadSeeker, os.FileInfo, error) {
	key := vaultKeyBytes()
	if key == nil {
		return nil, nil, errMediaVaultKey
	}
	f, err := os.Open(diskPath)
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	hdr := make([]byte, mediaEncHeaderSize)
	if _, err := io.ReadFull(f, hdr); err != nil || !bytes.Equal(hdr[0:8], mediaEncMagic) {
		_ = f.Close()
		return nil, nil, errMediaVaultKey
	}
	salt := append([]byte(nil), hdr[8:24]...)
	pfx := append([]byte(nil), hdr[24:32]...)
	plainSize := int64(binary.BigEndian.Uint64(hdr[32:40]))
	gcm, err := deriveMediaGCM(key, salt)
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return &encMediaReadSeeker{
		f:         f,
		gcm:       gcm,
		salt:      salt,
		pfx:       pfx,
		plainSize: plainSize,
		cachedIdx: -1,
		rawBuf:    make([]byte, mediaEncDiskChunk),
	}, fi, nil
}

func (e *encMediaReadSeeker) Close() error {
	return e.f.Close()
}

func (e *encMediaReadSeeker) Seek(offset int64, whence int) (int64, error) {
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

func (e *encMediaReadSeeker) loadChunk(idx int64) error {
	if e.cachedIdx == idx {
		return nil
	}
	startPlain := idx * mediaEncChunkSize
	if startPlain >= e.plainSize {
		return io.EOF
	}
	expectPlain := e.plainSize - startPlain
	if expectPlain > mediaEncChunkSize {
		expectPlain = mediaEncChunkSize
	}
	expectDisk := int(expectPlain) + mediaEncTagSize
	diskOff := int64(mediaEncHeaderSize) + idx*mediaEncDiskChunk
	if _, err := e.f.Seek(diskOff, io.SeekStart); err != nil {
		return err
	}
	if _, err := io.ReadFull(e.f, e.rawBuf[:expectDisk]); err != nil {
		return errMediaVaultKey
	}
	pt, err := e.gcm.Open(e.cachedBuf[:0], chunkNonce(e.pfx, uint64(idx)), e.rawBuf[:expectDisk], chunkAAD(e.salt, uint64(idx)))
	if err != nil {
		return errMediaVaultKey
	}
	e.cachedBuf = pt
	e.cachedIdx = idx
	return nil
}

func (e *encMediaReadSeeker) Read(p []byte) (int, error) {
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

// openMediaReadSeeker returns a plaintext ReadSeeker for either local (encrypted or legacy)
// files or remote SUDENC1 objects stored in S3/R2.
func openMediaReadSeeker(diskPath string) (io.ReadSeekCloser, os.FileInfo, error) {
	enc, err := isMediaFileEncrypted(diskPath)
	if err != nil {
		if os.IsNotExist(err) {
			if cfg := loadS3Config(); cfg != nil {
				rs, _, serr := openS3EncMedia(cfg, filepath.Base(diskPath))
				if serr != nil {
					return nil, nil, serr
				}
				return rs, nil, nil
			}
		}
		return nil, nil, err
	}
	if !enc {
		f, err := os.Open(diskPath)
		if err != nil {
			return nil, nil, err
		}
		fi, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return nil, nil, err
		}
		return f, fi, nil
	}
	return openEncMediaFile(diskPath)
}

// serveMediaFile serves legacy plaintext files via http.ServeFile, local SUDENC1 files
// via http.ServeContent, and remote S3/R2 SUDENC1 objects via Range-backed chunk decryption.
// On error, it clears any immutable cache headers so browsers/WebViews never cache a 404/500.
func serveMediaFile(w http.ResponseWriter, r *http.Request, diskPath string) {
	fail := func(status int, msg string) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Del("Content-Disposition")
		writeErr(w, status, msg)
	}
	enc, err := isMediaFileEncrypted(diskPath)
	if err != nil {
		if os.IsNotExist(err) {
			if cfg := loadS3Config(); cfg != nil {
				rs, mt, serr := openS3EncMedia(cfg, filepath.Base(diskPath))
				if serr != nil {
					if errors.Is(serr, os.ErrNotExist) {
						fail(http.StatusNotFound, "file not found")
						return
					}
					fail(http.StatusInternalServerError, serr.Error())
					return
				}
				defer rs.Close()
				if rs.plainSize > 0 {
					if err := rs.loadChunk(0); err != nil {
						fail(http.StatusInternalServerError, err.Error())
						return
					}
				}
				http.ServeContent(w, r, "", mt, rs)
				return
			}
			fail(http.StatusNotFound, "file not found")
			return
		}
		fail(http.StatusInternalServerError, err.Error())
		return
	}
	if !enc {
		http.ServeFile(w, r, diskPath)
		return
	}
	rs, fi, err := openEncMediaFile(diskPath)
	if err != nil {
		fail(http.StatusInternalServerError, err.Error())
		return
	}
	defer rs.Close()
	// Pre-decrypt chunk 0 before http.ServeContent commits HTTP 200 headers,
	// so wrong keys or corrupted files fail cleanly with HTTP 500.
	if rs.plainSize > 0 {
		if err := rs.loadChunk(0); err != nil {
			fail(http.StatusInternalServerError, err.Error())
			return
		}
	}
	http.ServeContent(w, r, "", fi.ModTime(), rs)
}

// encryptExistingUploads idempotently migrates plaintext files in uploadsDir to SUDENC1.
func encryptExistingUploads(uploadsDir string) (encrypted, skipped int, err error) {
	if !vaultEnabled() {
		return 0, 0, errMediaVaultKey
	}
	entries, err := os.ReadDir(uploadsDir)
	if err != nil {
		return 0, 0, err
	}
	for _, ent := range entries {
		if ent.IsDir() || strings.HasSuffix(ent.Name(), ".enc.tmp") {
			continue
		}
		p := filepath.Join(uploadsDir, ent.Name())
		enc, err := isMediaFileEncrypted(p)
		if err != nil {
			return encrypted, skipped, fmt.Errorf("check %s: %w", ent.Name(), err)
		}
		if enc {
			skipped++
			continue
		}
		fi, err := os.Stat(p)
		if err != nil {
			return encrypted, skipped, err
		}
		src, err := os.Open(p)
		if err != nil {
			return encrypted, skipped, err
		}
		tmpPath := p + ".enc.tmp"
		_ = os.Remove(tmpPath)
		_, _, saveErr := saveStreamLocal(tmpPath, src, fi.Size()+1, nil)
		_ = src.Close()
		if saveErr != nil {
			_ = os.Remove(tmpPath)
			return encrypted, skipped, fmt.Errorf("encrypt %s: %w", ent.Name(), saveErr)
		}
		_ = os.Chmod(tmpPath, fi.Mode().Perm())
		if err := os.Rename(tmpPath, p); err != nil {
			_ = os.Remove(tmpPath)
			return encrypted, skipped, err
		}
		_ = os.Chtimes(p, fi.ModTime(), fi.ModTime())
		encrypted++
	}
	return encrypted, skipped, nil
}
