package main

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/bootdotdev/learn-file-storage-s3-golang-starter/internal/auth"
	"github.com/google/uuid"
)

func (cfg *apiConfig) handlerUploadThumbnail(w http.ResponseWriter, r *http.Request) {
	// Get and Parse Video ID
	videoIDString := r.PathValue("videoID")
	videoID, err := uuid.Parse(videoIDString)
	if err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid ID", err)
		return
	}

	// Validate JWT token
	token, err := auth.GetBearerToken(r.Header)
	if err != nil {
		respondWithError(w, http.StatusUnauthorized, "Couldn't find JWT", err)
		return
	}

	// Get user ID
	userID, err := auth.ValidateJWT(token, cfg.jwtSecret)
	if err != nil {
		respondWithError(w, http.StatusUnauthorized, "Couldn't validate JWT", err)
		return
	}


	fmt.Println("uploading thumbnail for video", videoID, "by user", userID)

	// Parse the form data
	const maxMemory = 10 << 20 
	if err = r.ParseMultipartForm(maxMemory); err != nil {
		respondWithError(w, http.StatusBadRequest, "Error parsing multipart form", err)
		return
	}

	// Get image data from the form
	file, header, err := r.FormFile("thumbnail")
	if err != nil {
		respondWithError(w, http.StatusBadRequest, "Unable to parse from file", err)
		return 
	}
	defer file.Close()

	// Get media type
	mediaType := header.Header.Get("Content-Type")
	mimeType, _, err := mime.ParseMediaType(mediaType)
	if err != nil {
		respondWithError(w, http.StatusBadRequest, "Error parsing media type", err)
		return
	}
	fmt.Print(mimeType)
	if mimeType != "image/jpeg" && mimeType != "image/png" {
		respondWithError(w, http.StatusBadRequest, "Invalid media type", err)
		return
	}

	// Fetch video from database 
	video, err := cfg.db.GetVideo(videoID)
	if err != nil {
		respondWithError(w, http.StatusNotFound, "Error getting video from the database", err)
		return
	}
	
	// Validate authorization
	if video.UserID != userID {
		respondWithError(w, http.StatusUnauthorized, "Unauthorized to get this video", nil)
		return
	}

	// Save to assets folder
	key := make([]byte, 32)
	rand.Read(key)
	base64RandomStr := base64.RawURLEncoding.EncodeToString(key)
	fileName := filepath.Join(cfg.assetsRoot, base64RandomStr + "." + getExtension(mediaType))
	savedPath, err := os.Create(fileName)
	if err != nil {
		respondWithError(w, 500, "Error creating file", err)
		return
	}
	_, err = io.Copy(savedPath, file)
	if err != nil {
		respondWithError(w, 500, "Error saving thumbnail", err)
		return
	}

	// Update video metadata & database record
	serverURL := fmt.Sprintf("http://localhost:%s/", "8091")
	thumbnailURL := serverURL + fileName
	video.ThumbnailURL = &thumbnailURL
	if err = cfg.db.UpdateVideo(video); err != nil {
		respondWithError(w, 500, "Error updating the database", err)
		return
	}

	// Send response
	respondWithJSON(w, http.StatusOK, video)
	fmt.Println("Thumbnail has been uploaded successfully")
}

func getExtension(mediaType string) string {
	_, after, found := strings.Cut(mediaType, "/")
	if !found {
		return "bin"
	}
	return after
}