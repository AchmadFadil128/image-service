package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"image-service/internal/config"
)

// ImageMetadata stores details about an uploaded image.
type ImageMetadata struct {
	ID        string    `json:"id"`
	URL       string    `json:"url"`
	Filename  string    `json:"filename"`
	Size      int64     `json:"size"`
	MimeType  string    `json:"mime_type"`
	Path      string    `json:"-"`
	CreatedAt time.Time `json:"created_at"`
}

// Server hosts the HTTP API for image storage.
type Server struct {
	conf     config.Config
	mu       sync.RWMutex
	metadata map[string]ImageMetadata
}

// New constructs a Server with the provided configuration.
func New(conf config.Config) *Server {
	return &Server{
		conf:     conf,
		metadata: make(map[string]ImageMetadata),
	}
}

// Router returns the HTTP handler with all routes registered.
func (s *Server) Router() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/images/upload", s.handleUpload)
	mux.HandleFunc("/api/images/", s.handleImageByID)
	return s.withCORS(mux)
}

func (s *Server) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		
		// Handle preflight OPTIONS request
		if r.Method == http.MethodOptions {
			s.setCORSHeaders(w, origin)
			w.WriteHeader(http.StatusNoContent)
			return
		}

		// Set CORS headers for all requests
		s.setCORSHeaders(w, origin)
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) setCORSHeaders(w http.ResponseWriter, origin string) {
	if s.conf.AllowedOrigins == "*" {
		w.Header().Set("Access-Control-Allow-Origin", "*")
	} else if origin != "" {
		// Check if origin is in allowed list
		allowed := strings.Split(s.conf.AllowedOrigins, ",")
		for _, allowedOrigin := range allowed {
			if strings.TrimSpace(allowedOrigin) == origin {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				break
			}
		}
	}

	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Accept")
	w.Header().Set("Access-Control-Max-Age", "3600")
}

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	if err := ensureDir(s.conf.UploadDir); err != nil {
		s.writeError(w, http.StatusInternalServerError, "Failed to prepare upload directory")
		return
	}

	maxBytes := s.conf.MaxFileSize + 1024 // small overhead for multipart headers
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)

	if err := r.ParseMultipartForm(s.conf.MaxFileSize); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) || strings.Contains(err.Error(), "multipart: NextPart: EOF") {
			s.writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("File size exceeds maximum limit of %d bytes", s.conf.MaxFileSize))
			return
		}
		s.writeError(w, http.StatusBadRequest, "Invalid multipart form data")
		return
	}

	file, fileHeader, err := r.FormFile("file")
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "File field 'file' is required")
		return
	}
	defer file.Close()

	buffer := &bytes.Buffer{}
	limitedReader := io.LimitReader(file, s.conf.MaxFileSize+1)
	written, err := io.Copy(buffer, limitedReader)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "Failed to read uploaded file")
		return
	}

	if written > s.conf.MaxFileSize {
		s.writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("File size exceeds maximum limit of %d bytes", s.conf.MaxFileSize))
		return
	}

	fileBytes := buffer.Bytes()
	mimeType, err := s.detectMimeType(fileHeader, fileBytes)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if _, ok := s.conf.AllowedMIMETypes[mimeType]; !ok {
		s.writeError(w, http.StatusBadRequest, "Invalid file type. Only image files are allowed")
		return
	}

	fileID := uuid.NewString()
	extension := pickExtension(fileHeader.Filename, mimeType)
	filename := fmt.Sprintf("%s%s", fileID, extension)
	filePath := filepath.Join(s.conf.UploadDir, filename)

	if err := os.WriteFile(filePath, fileBytes, 0o644); err != nil {
		s.writeError(w, http.StatusInternalServerError, "Failed to upload image")
		return
	}

	meta := ImageMetadata{
		ID:        fileID,
		URL:       fmt.Sprintf("%s/api/images/%s", s.conf.BaseURL, fileID),
		Filename:  fileHeader.Filename,
		Size:      written,
		MimeType:  mimeType,
		Path:      filePath,
		CreatedAt: time.Now().UTC(),
	}

	s.mu.Lock()
	s.metadata[fileID] = meta
	s.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)

	resp := map[string]interface{}{
		"id":         meta.ID,
		"url":        meta.URL,
		"filename":   meta.Filename,
		"size":       meta.Size,
		"mime_type":  meta.MimeType,
		"created_at": meta.CreatedAt.Format(time.RFC3339),
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *Server) handleImageByID(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/images/")
	if id == "" {
		s.writeError(w, http.StatusBadRequest, "Image ID is required")
		return
	}

	meta, ok := s.lookupMetadata(id)
	if !ok {
		s.writeError(w, http.StatusNotFound, "Image not found")
		return
	}

	switch r.Method {
	case http.MethodGet:
		s.serveImage(w, r, meta)
	case http.MethodDelete:
		s.deleteImage(w, meta)
	default:
		s.writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

func (s *Server) serveImage(w http.ResponseWriter, r *http.Request, meta ImageMetadata) {
	w.Header().Set("Content-Type", meta.MimeType)
	http.ServeFile(w, r, meta.Path)
}

func (s *Server) deleteImage(w http.ResponseWriter, meta ImageMetadata) {
	if err := os.Remove(meta.Path); err != nil && !os.IsNotExist(err) {
		s.writeError(w, http.StatusInternalServerError, "Failed to delete image")
		return
	}

	s.mu.Lock()
	delete(s.metadata, meta.ID)
	s.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"message": "Image deleted successfully",
	})
}

func (s *Server) lookupMetadata(id string) (ImageMetadata, bool) {
	s.mu.RLock()
	meta, ok := s.metadata[id]
	s.mu.RUnlock()
	if ok {
		return meta, true
	}

	pathPattern := filepath.Join(s.conf.UploadDir, id+"*")
	matches, err := filepath.Glob(pathPattern)
	if err != nil || len(matches) == 0 {
		return ImageMetadata{}, false
	}

	filePath := matches[0]
	info, err := os.Stat(filePath)
	if err != nil {
		return ImageMetadata{}, false
	}

	file, err := os.Open(filePath)
	if err != nil {
		return ImageMetadata{}, false
	}
	defer file.Close()

	sniff := make([]byte, 512)
	n, err := file.Read(sniff)
	if err != nil && !errors.Is(err, io.EOF) {
		return ImageMetadata{}, false
	}

	mimeType := http.DetectContentType(sniff[:n])
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}

	meta = ImageMetadata{
		ID:        id,
		URL:       fmt.Sprintf("%s/api/images/%s", s.conf.BaseURL, id),
		Filename:  filepath.Base(filePath),
		Size:      info.Size(),
		MimeType:  strings.ToLower(mimeType),
		Path:      filePath,
		CreatedAt: info.ModTime().UTC(),
	}

	s.mu.Lock()
	s.metadata[id] = meta
	s.mu.Unlock()

	return meta, true
}

func (s *Server) writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": msg,
	})
}

func (s *Server) detectMimeType(header *multipart.FileHeader, content []byte) (string, error) {
	var mimeType string
	if header != nil {
		mimeType = header.Header.Get("Content-Type")
	}
	if mimeType == "" {
		sniff := content
		if len(sniff) > 512 {
			sniff = sniff[:512]
		}
		mimeType = http.DetectContentType(sniff)
	}

	if mimeType == "" {
		return "", errors.New("unable to determine mime type")
	}

	return strings.ToLower(mimeType), nil
}

func pickExtension(originalFilename, mimeType string) string {
	ext := strings.ToLower(filepath.Ext(originalFilename))
	if ext != "" {
		return ext
	}

	extensions, err := mime.ExtensionsByType(mimeType)
	if err == nil && len(extensions) > 0 {
		return extensions[0]
	}

	return ""
}

func ensureDir(path string) error {
	return os.MkdirAll(path, 0o755)
}
