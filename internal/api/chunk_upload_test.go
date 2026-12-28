package api_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/apitest"
	"github.com/fwy-dev/WispFeed/internal/media"
	"github.com/fwy-dev/WispFeed/internal/platform/objectstore"
	"github.com/fwy-dev/WispFeed/internal/posts"
)

// multipartTestStorage 在内存中模拟 S3/MinIO 的分片上传、合并和中止语义。
type multipartTestStorage struct {
	mu      sync.Mutex
	objects map[string][]byte
	uploads map[string]map[int][]byte
	seq     int
}

func newMultipartTestStorage() *multipartTestStorage {
	return &multipartTestStorage{
		objects: map[string][]byte{},
		uploads: map[string]map[int][]byte{},
	}
}

func (s *multipartTestStorage) Open(_ context.Context, key string) (io.ReadSeekCloser, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.objects[key]
	if !ok {
		return nil, errors.New("not found")
	}
	return testFile{bytes.NewReader(slices.Clone(b))}, nil
}

func (s *multipartTestStorage) Put(_ context.Context, key string, r io.Reader, _ int64, _ string) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = b
	return nil
}

func (s *multipartTestStorage) Remove(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects, key)
	return nil
}

func (s *multipartTestStorage) NewMultipart(_ context.Context, key, _ string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	id := fmt.Sprintf("mp-%d-%s", s.seq, key)
	s.uploads[id] = map[int][]byte{}
	return id, nil
}

func (s *multipartTestStorage) PutPart(_ context.Context, _ string, uploadID string, partNumber int, src io.Reader, _ int64) (string, error) {
	b, err := io.ReadAll(src)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	parts, ok := s.uploads[uploadID]
	if !ok {
		return "", errors.New("unknown multipart upload")
	}
	parts[partNumber] = b
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8]), nil
}

func (s *multipartTestStorage) CompleteMultipart(_ context.Context, key, uploadID string, parts []objectstore.CompletedPart) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	stored, ok := s.uploads[uploadID]
	if !ok {
		return errors.New("unknown multipart upload")
	}
	var assembled bytes.Buffer
	for _, p := range parts {
		chunk, exists := stored[p.PartNumber]
		if !exists {
			return fmt.Errorf("missing part %d", p.PartNumber)
		}
		assembled.Write(chunk)
	}
	s.objects[key] = assembled.Bytes()
	delete(s.uploads, uploadID)
	return nil
}

func (s *multipartTestStorage) AbortMultipart(_ context.Context, _ string, uploadID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.uploads, uploadID)
	return nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func putChunk(t *testing.T, h http.Handler, token, uploadID string, part int, chunk []byte, hash string, want int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), "PUT", fmt.Sprintf("/uploads/%s/parts/%d", uploadID, part), bytes.NewReader(chunk))
	r.Header.Set("Authorization", "Bearer "+token)
	if hash != "" {
		r.Header.Set("X-Chunk-SHA256", hash)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("PUT part %d: got %d (%s), want %d", part, w.Code, w.Body.String(), want)
	}
	return w
}

func TestChunkUploadResumeChecksumAndPublish(t *testing.T) {
	cfg := apitest.New(t, 1000)
	store := newMultipartTestStorage()
	cfg.Storage = store
	cfg.MinChunkSize = 32 // 测试使用小分片，快速覆盖多片续传、校验与合并
	h := cfg.Router(t.Context())

	alice := signup(t, h, "alice")
	bob := signup(t, h, "bob")

	// 生成真实 PNG 图片并拆成 3 片（末片长度小于 chunkSize，覆盖不整除场景）
	full := makePNG(t)
	if len(full) < 80 {
		t.Fatalf("PNG 太小，无法分片: %d", len(full))
	}
	chunkSize := len(full)/3 + 1
	c1 := full[0:chunkSize]
	c2 := full[chunkSize : 2*chunkSize]
	c3 := full[2*chunkSize:]
	fullHash := sha256Hex(full)

	initBody := fmt.Sprintf(`{"filename":"photo.png","content_type":"image/png","file_size":%d,"chunk_size":%d,"file_sha256":%q}`, len(full), chunkSize, fullHash)
	wInit := request(t, h, "POST", "/uploads/init", alice, initBody, 201)
	var session media.ChunkSessionView
	json.Unmarshal(wInit.Body.Bytes(), &session)
	if session.UploadID == "" || session.TotalChunks != 3 || session.Resumed || len(session.UploadedParts) != 0 {
		t.Fatalf("初始化分片会话异常: %+v", session)
	}

	// 校验他人不可读取或上传该会话
	request(t, h, "GET", "/uploads/"+session.UploadID, bob, "", 404)
	putChunk(t, h, bob, session.UploadID, 1, c1, sha256Hex(c1), 404)

	// 逐片校验：错误 SHA-256 或错误字节数均被拒绝（400）
	putChunk(t, h, alice, session.UploadID, 1, c1, strings.Repeat("0", 64), 400)
	putChunk(t, h, alice, session.UploadID, 1, c1[:10], sha256Hex(c1[:10]), 400)

	// 先乱序上传第 1 片和第 3 片，中途模拟断线
	putChunk(t, h, alice, session.UploadID, 1, c1, sha256Hex(c1), 200)
	putChunk(t, h, alice, session.UploadID, 3, c3, sha256Hex(c3), 200)

	// 缺少第 2 片时禁止合并
	request(t, h, "POST", fmt.Sprintf("/uploads/%s/complete", session.UploadID), alice, "", 400)

	// 断点续传：再次调用 init（同用户同 file_sha256），直接恢复原会话并返回已传分片 [1, 3]
	wResume := request(t, h, "POST", "/uploads/init", alice, initBody, 200)
	var resumed media.ChunkSessionView
	json.Unmarshal(wResume.Body.Bytes(), &resumed)
	if !resumed.Resumed || resumed.UploadID != session.UploadID || !slices.Equal(resumed.UploadedParts, []int{1, 3}) {
		t.Fatalf("断点续传未恢复已有分片: %+v", resumed)
	}

	// 查询状态接口也返回一致的已传分片
	var status media.ChunkSessionView
	json.Unmarshal(request(t, h, "GET", "/uploads/"+session.UploadID, alice, "", 200).Body.Bytes(), &status)
	if !slices.Equal(status.UploadedParts, []int{1, 3}) {
		t.Fatalf("状态查询异常: %+v", status)
	}

	// 补传缺失的第 2 片后合并，生成 ready 状态的 post_media
	putChunk(t, h, alice, session.UploadID, 2, c2, sha256Hex(c2), 200)
	wDone := request(t, h, "POST", fmt.Sprintf("/uploads/%s/complete", session.UploadID), alice, "", 201)
	var uploaded media.Upload
	json.Unmarshal(wDone.Body.Bytes(), &uploaded)
	if uploaded.MediaID <= 0 || uploaded.MediaType != posts.MediaImage || uploaded.SizeBytes != int64(len(full)) || uploaded.Status != posts.MediaReady {
		t.Fatalf("合并后媒体结果异常: %+v", uploaded)
	}
	// 重复调用 complete 幂等返回同一 media_id
	var uploadedAgain media.Upload
	json.Unmarshal(request(t, h, "POST", fmt.Sprintf("/uploads/%s/complete", session.UploadID), alice, "", 201).Body.Bytes(), &uploadedAgain)
	if uploadedAgain.MediaID != uploaded.MediaID {
		t.Fatalf("重复 complete 未幂等: %d vs %d", uploadedAgain.MediaID, uploaded.MediaID)
	}

	// 将分片合并后的 media_id 直接用于发帖并下载核对字节完全一致
	request(t, h, "POST", "/posts", alice, fmt.Sprintf(`{"body":"chunked photo","media_ids":[%d]}`, uploaded.MediaID), 201)
	wGet := request(t, h, "GET", fmt.Sprintf("/media/%d", uploaded.MediaID), "", "", 200)
	if !bytes.Equal(wGet.Body.Bytes(), full) {
		t.Fatal("合并后的文件内容与原文件不一致")
	}

	// 整文件哈希不匹配时，合并必须拒绝并清理对象
	fakeBody := fmt.Sprintf(`{"filename":"bad.png","content_type":"image/png","file_size":%d,"chunk_size":%d,"file_sha256":%q}`, len(full), len(full), strings.Repeat("a", 64))
	var badSession media.ChunkSessionView
	json.Unmarshal(request(t, h, "POST", "/uploads/init", alice, fakeBody, 201).Body.Bytes(), &badSession)
	putChunk(t, h, alice, badSession.UploadID, 1, full, sha256Hex(full), 200)
	request(t, h, "POST", fmt.Sprintf("/uploads/%s/complete", badSession.UploadID), alice, "", 400)

	// 伪造图片内容（文本冒充 PNG，即使整文件哈希正确）也必须在合并后被魔数校验拦截（415）
	fakeImg := bytes.Repeat([]byte("not-a-png!"), 5)
	fakeImgInit := fmt.Sprintf(`{"filename":"fake.png","content_type":"image/png","file_size":%d,"chunk_size":%d,"file_sha256":%q}`, len(fakeImg), len(fakeImg), sha256Hex(fakeImg))
	var fakeSession media.ChunkSessionView
	json.Unmarshal(request(t, h, "POST", "/uploads/init", alice, fakeImgInit, 201).Body.Bytes(), &fakeSession)
	putChunk(t, h, alice, fakeSession.UploadID, 1, fakeImg, sha256Hex(fakeImg), 200)
	request(t, h, "POST", fmt.Sprintf("/uploads/%s/complete", fakeSession.UploadID), alice, "", 415)

	// 取消未完成会话
	var abortSession media.ChunkSessionView
	json.Unmarshal(request(t, h, "POST", "/uploads/init", bob, initBody, 201).Body.Bytes(), &abortSession)
	request(t, h, "DELETE", "/uploads/"+abortSession.UploadID, bob, "", 204)
	putChunk(t, h, bob, abortSession.UploadID, 1, c1, sha256Hex(c1), 404)
}
