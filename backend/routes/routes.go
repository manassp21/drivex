package routes

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"
	"golang.org/x/time/rate"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/manassp21/drivex/backend/database"
	"github.com/manassp21/drivex/backend/internal/auth"
	authmw "github.com/manassp21/drivex/backend/internal/middleware"
	"github.com/manassp21/drivex/backend/internal/models"
	"github.com/manassp21/drivex/backend/internal/storage"
)

const (
	maxJSONBody = 1 << 20
	maxUpload   = 25 << 20
	maxName     = 255
)

var fileStorage storage.Storage

var dummyHash, _ = auth.HashPassword("dummy-password-for-timing")

type RegisterRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type CreateFolderRequest struct {
	Name     string  `json:"name"`
	ParentID *string `json:"parent_id,omitempty"`
}

type LoginResponse struct {
	User  *models.User `json:"user"`
	Token string       `json:"token"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func isUUID(s string) bool {
	_, err := uuid.Parse(s)
	return err == nil && len(s) == 36
}

func normalizeEmail(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func currentUser(w http.ResponseWriter, r *http.Request) (string, bool) {
	id, ok := authmw.GetUserID(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}
	return id, ok
}

func dbError(w http.ResponseWriter, err error, what string) {
	if errors.Is(err, database.ErrNotFound) {
		http.Error(w, what+" not found", http.StatusNotFound)
		return
	}
	log.Printf("db error (%s): %v", what, err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func cleanName(n string) string {
	n = path.Base(strings.ReplaceAll(n, "\\", "/"))
	if n == "." || n == "/" || n == "" {
		return "unnamed"
	}
	if len(n) > maxName {
		n = n[:maxName]
	}
	return n
}

func NewRouter(store storage.Storage) *chi.Mux {
	general := authmw.NewIPLimiter(20, 60)
	strict := authmw.NewIPLimiter(rate.Every(6*time.Second), 10)
	return newRouter(store, general.Middleware, strict.Middleware)
}

func newRouter(store storage.Storage, limiter, authLimiter func(http.Handler) http.Handler) *chi.Mux {
	fileStorage = store
	r := chi.NewRouter()

	r.Use(chimw.Logger)
	r.Use(chimw.Recoverer)
	r.Route("/api/users", func(r chi.Router) {
		r.With(authLimiter).Post("/register", RegisterUser)
		r.With(authLimiter).Post("/login", loginUser)
		r.With(authmw.AuthMiddleware).Get("/me", getMe)
	})

	r.Get("/health", healthHandler)

	r.Route("/api/auth", func(r chi.Router) {
		r.Post("/refresh", refreshHandler)
		r.Post("/logout", logoutHandler)
	})

	r.Group(func(r chi.Router) {
		r.Use(authmw.AuthMiddleware)
		r.Use(limiter)

		r.Route("/api/folders", func(r chi.Router) {
			r.Get("/", listFolders)
			r.Post("/", createFolder)
			r.Get("/{id}", getFolder)
			r.Delete("/{id}", deleteFolder)
			r.Post("/{id}/restore", restoreFolder)
		})

		r.Route("/api/files", func(r chi.Router) {
			r.Get("/", listFiles)
			r.Post("/", uploadFile)
			r.Get("/{id}", getFile)
			r.Get("/{id}/download", downloadFile)
			r.Delete("/{id}", deleteFile)
			r.Post("/{id}/restore", restoreFile)
		})

		r.Route("/api/trash", func(r chi.Router) {
			r.Get("/", listTrash)
			r.Delete("/", emptyTrash)
			r.Delete("/files/{id}", purgeFile)
			r.Delete("/folders/{id}", purgeFolder)
		})
	})

	return r
}

func healthHandler(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("ok"))
}

func getMe(w http.ResponseWriter, r *http.Request) {
	id, ok := currentUser(w, r)
	if !ok {
		return
	}
	user, err := database.GetUserByID(r.Context(), id)
	if err != nil {
		http.Error(w, "user not found", http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, user)
}

func RegisterUser(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var req RegisterRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	email := normalizeEmail(req.Email)
	if len(email) < 3 || len(email) > 254 || !strings.Contains(email, "@") {
		http.Error(w, "invalid email", http.StatusBadRequest)
		return
	}
	if len(req.Password) < 8 || len(req.Password) > 72 {
		http.Error(w, "password must be 8-72 characters", http.StatusBadRequest)
		return
	}

	pwHash, err := auth.HashPassword(req.Password)
	if err != nil {
		log.Println("hash error:", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	user, err := database.CreateUser(r.Context(), email, pwHash)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			http.Error(w, "email already registered", http.StatusConflict)
			return
		}
		log.Println("CreateUser error:", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, user)
}

func loginUser(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var req RegisterRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	user, err := database.GetUserByEmail(r.Context(), normalizeEmail(req.Email))
	if err != nil {
		auth.ComparePassword(req.Password, dummyHash)
		log.Println("login lookup error:", err)
		http.Error(w, "invalid email or password", http.StatusUnauthorized)
		return
	}
	if err := auth.ComparePassword(req.Password, user.PasswordHash); err != nil {
		http.Error(w, "invalid email or password", http.StatusUnauthorized)
		return
	}

	token, err := issueSession(w, r, user.ID)
	if err != nil {
		log.Println("token error:", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, LoginResponse{User: user, Token: token})
}

func createFolder(w http.ResponseWriter, r *http.Request) {
	ownerID, ok := currentUser(w, r)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var req CreateFolderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > maxName {
		http.Error(w, "folder name must be 1-255 characters", http.StatusBadRequest)
		return
	}
	if req.ParentID != nil && *req.ParentID == "" {
		req.ParentID = nil
	}
	if req.ParentID != nil && !isUUID(*req.ParentID) {
		http.Error(w, "invalid parent_id", http.StatusBadRequest)
		return
	}

	folder, err := database.CreateFolder(r.Context(), req.Name, ownerID, req.ParentID)
	if err != nil {
		dbError(w, err, "parent folder")
		return
	}
	writeJSON(w, http.StatusCreated, folder)
}

func listFolders(w http.ResponseWriter, r *http.Request) {
	ownerID, ok := currentUser(w, r)
	if !ok {
		return
	}

	var parentID *string
	if pid := r.URL.Query().Get("parent_id"); pid != "" {
		if !isUUID(pid) {
			http.Error(w, "invalid parent_id", http.StatusBadRequest)
			return
		}
		parentID = &pid
	}

	folders, err := database.ListFolders(r.Context(), ownerID, parentID)
	if err != nil {
		dbError(w, err, "folders")
		return
	}
	writeJSON(w, http.StatusOK, folders)
}

func getFolder(w http.ResponseWriter, r *http.Request) {
	ownerID, ok := currentUser(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	if !isUUID(id) {
		http.Error(w, "folder not found", http.StatusNotFound)
		return
	}
	folder, err := database.GetFolder(r.Context(), id, ownerID)
	if err != nil {
		dbError(w, err, "folder")
		return
	}
	writeJSON(w, http.StatusOK, folder)
}

func deleteFolder(w http.ResponseWriter, r *http.Request) {
	ownerID, ok := currentUser(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	if !isUUID(id) {
		http.Error(w, "folder not found", http.StatusNotFound)
		return
	}
	if err := database.DeleteFolder(r.Context(), id, ownerID); err != nil {
		dbError(w, err, "folder")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func listFiles(w http.ResponseWriter, r *http.Request) {
	ownerID, ok := currentUser(w, r)
	if !ok {
		return
	}

	var folderID *string
	if fid := r.URL.Query().Get("folder_id"); fid != "" {
		if !isUUID(fid) {
			http.Error(w, "invalid folder_id", http.StatusBadRequest)
			return
		}
		folderID = &fid
	}

	files, err := database.ListFiles(r.Context(), ownerID, folderID)
	if err != nil {
		dbError(w, err, "files")
		return
	}
	writeJSON(w, http.StatusOK, files)
}

func uploadFile(w http.ResponseWriter, r *http.Request) {
	ownerID, ok := currentUser(w, r)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxUpload)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "file too large (max 25 MB)", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "could not parse form", http.StatusBadRequest)
		}
		return
	}
	defer r.MultipartForm.RemoveAll()

	file, header, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "file field is required", http.StatusBadRequest)
		return
	}
	defer file.Close()

	var folderID *string
	if fid := r.FormValue("folder_id"); fid != "" {
		if !isUUID(fid) {
			http.Error(w, "invalid folder_id", http.StatusBadRequest)
			return
		}
		if _, err := database.GetFolder(r.Context(), fid, ownerID); err != nil {
			dbError(w, err, "parent folder")
			return
		}
		folderID = &fid
	}

	name := cleanName(header.Filename)
	storageKey := uuid.NewString()

	mimeType := header.Header.Get("Content-Type")
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}

	if err := fileStorage.Upload(r.Context(), storageKey, file, header.Size, mimeType); err != nil {
		log.Println("storage upload error:", err)
		http.Error(w, "failed to save file", http.StatusInternalServerError)
		return
	}

	fileRecord, err := database.CreateFile(r.Context(), name, ownerID, folderID, header.Size, mimeType, storageKey)
	if err != nil {
		if delErr := fileStorage.Delete(r.Context(), storageKey); delErr != nil {
			log.Println("orphan cleanup failed:", storageKey, delErr)
		}
		log.Println("CreateFile error:", err)
		http.Error(w, "failed to save file record", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, fileRecord)
}

func getFile(w http.ResponseWriter, r *http.Request) {
	ownerID, ok := currentUser(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	if !isUUID(id) {
		http.Error(w, "file not found", http.StatusNotFound)
		return
	}
	file, err := database.GetFile(r.Context(), id, ownerID)
	if err != nil {
		dbError(w, err, "file")
		return
	}
	writeJSON(w, http.StatusOK, file)
}

func downloadFile(w http.ResponseWriter, r *http.Request) {
	ownerID, ok := currentUser(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	if !isUUID(id) {
		http.Error(w, "file not found", http.StatusNotFound)
		return
	}
	file, err := database.GetFile(r.Context(), id, ownerID)
	if err != nil {
		dbError(w, err, "file")
		return
	}

	body, err := fileStorage.Download(r.Context(), file.StorageKey)
	if err != nil {
		log.Println("storage download error:", err)
		http.Error(w, "file missing from storage", http.StatusInternalServerError)
		return
	}
	defer body.Close()

	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": file.Name})
	if disposition == "" {
		disposition = "attachment"
	}
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("Content-Type", file.MimeType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if _, err := io.Copy(w, body); err != nil {
		log.Println("download stream error:", err)
	}
}

func deleteFile(w http.ResponseWriter, r *http.Request) {
	ownerID, ok := currentUser(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	if !isUUID(id) {
		http.Error(w, "file not found", http.StatusNotFound)
		return
	}
	// Soft delete: the blob stays in storage until the item is purged.
	if err := database.DeleteFile(r.Context(), id, ownerID); err != nil {
		dbError(w, err, "file")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------- trash ----------

// idAndOwner pulls the signed-in user and a valid {id} URL param, or writes the error response.
func idAndOwner(w http.ResponseWriter, r *http.Request, what string) (id, ownerID string, ok bool) {
	ownerID, ok = currentUser(w, r)
	if !ok {
		return "", "", false
	}
	id = chi.URLParam(r, "id")
	if !isUUID(id) {
		http.Error(w, what+" not found", http.StatusNotFound)
		return "", "", false
	}
	return id, ownerID, true
}

func listTrash(w http.ResponseWriter, r *http.Request) {
	ownerID, ok := currentUser(w, r)
	if !ok {
		return
	}
	items, err := database.ListTrash(r.Context(), ownerID)
	if err != nil {
		dbError(w, err, "trash")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func restoreFile(w http.ResponseWriter, r *http.Request) {
	id, ownerID, ok := idAndOwner(w, r, "file")
	if !ok {
		return
	}
	if err := database.RestoreFile(r.Context(), id, ownerID); err != nil {
		dbError(w, err, "file")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func restoreFolder(w http.ResponseWriter, r *http.Request) {
	id, ownerID, ok := idAndOwner(w, r, "folder")
	if !ok {
		return
	}
	if err := database.RestoreFolder(r.Context(), id, ownerID); err != nil {
		dbError(w, err, "folder")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func purgeFile(w http.ResponseWriter, r *http.Request) {
	id, ownerID, ok := idAndOwner(w, r, "file")
	if !ok {
		return
	}
	if err := database.PurgeFile(r.Context(), fileStorage, id, ownerID); err != nil {
		dbError(w, err, "file")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func purgeFolder(w http.ResponseWriter, r *http.Request) {
	id, ownerID, ok := idAndOwner(w, r, "folder")
	if !ok {
		return
	}
	if err := database.PurgeFolder(r.Context(), fileStorage, id, ownerID); err != nil {
		dbError(w, err, "folder")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func emptyTrash(w http.ResponseWriter, r *http.Request) {
	ownerID, ok := currentUser(w, r)
	if !ok {
		return
	}
	items, err := database.ListTrash(r.Context(), ownerID)
	if err != nil {
		dbError(w, err, "trash")
		return
	}
	for _, it := range items {
		if it.Type == "folder" {
			err = database.PurgeFolder(r.Context(), fileStorage, it.ID, ownerID)
		} else {
			err = database.PurgeFile(r.Context(), fileStorage, it.ID, ownerID)
		}
		if err != nil && !errors.Is(err, database.ErrNotFound) {
			dbError(w, err, "trash")
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}