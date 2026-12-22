package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"os"
	"os/exec"
	
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/bootdotdev/learn-file-storage-s3-golang-starter/internal/auth"
	"github.com/google/uuid"
)

func (cfg *apiConfig) handlerUploadVideo(w http.ResponseWriter, r *http.Request) {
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


	fmt.Println("uploading video url for video", videoID, "by user", userID)


	// Parse the form data
	const maxMemory = 32 << 20		// 1 GB: largest upload allowed
	const maxUploadSize = 1 << 30	// 32 MB: how much to hold in RAM; the rest goes to disk
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadSize)
	if err = r.ParseMultipartForm(maxMemory); err != nil {
		respondWithError(w, http.StatusBadRequest, "Error parsing multipart form", err)
		return
	}

	// Get file data and header
	uploadedFile, header, err := r.FormFile("video")
	if err != nil {
		respondWithError(w, http.StatusBadRequest, "Fail getting video file", err)
		return
	}
	defer uploadedFile.Close()

	// Get media type
	mediaType := header.Header.Get("Content-Type")
	mimeType, _, err := mime.ParseMediaType(mediaType)
	if err != nil {
		respondWithError(w, http.StatusBadRequest, "Error parsing media type", err)
		return 
	}
	if mimeType != "video/mp4" {
		respondWithError(w, http.StatusBadRequest, "Invalid video type", err)
		return
	}

	// Save the uploaded file to temporary file on disk
	tmpFile, err := os.CreateTemp("", "tubely-upload.mp4")
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Error creating tmp file", err)
		return 
	}
	defer os.Remove(tmpFile.Name())
	defer tmpFile.Close()
	if _, err = io.Copy(tmpFile, uploadedFile); err != nil {
		respondWithError(w, http.StatusInternalServerError, "Error copying file from src to dst", err)
		return 
	}

	// Reset file pointer
	tmpFile.Seek(0, io.SeekStart)

	// Create a new file for fast processing video
	fastPath, err := processVideoForFastStart(tmpFile.Name())
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Error creating file with fast process video", err)
		return
	}
	fastFile, err := os.Open(fastPath)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Error opening fast file", err)
		return
	}
	defer fastFile.Close()

	// Upload video object to S3 
	ratio, err := getVideoAspectRatio(tmpFile.Name())
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Error getting the video aspect ratio", err)
		return
	}
	key := make([]byte, 32)
	rand.Read(key)
	base64RandomStr := base64.RawURLEncoding.EncodeToString(key)
	obj_key := ratio + "/" + base64RandomStr + "." + getExtension(mediaType)
	object := s3.PutObjectInput{
		Bucket: &cfg.s3Bucket,
		Key: &obj_key,
		Body: fastFile,
		ContentType: &mimeType,
	}
	if _, err := cfg.s3Client.PutObject(r.Context(), &object); err != nil {
		respondWithError(w, http.StatusInternalServerError, "Couldn't upload to S3", err)
		return
	}

	// Update Video URL
	dnsURL := fmt.Sprintf("https://%s/%s", cfg.s3CfDistribution, obj_key)
	video.VideoURL = &dnsURL
	if err = cfg.db.UpdateVideo(video); err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed updating the video url", err)
		return
	}

	// Send response
	respondWithJSON(w, http.StatusOK, video)
	fmt.Println("Video has been uploaded successfully")
}	


type StreamStruct struct {
	Streams	[]Stream `json:"streams"`
}
type Stream struct {
	Width int `json:"width"`
	Height int `json:"height"`
}
func getVideoAspectRatio(filePath string) (string, error) {
	// Declare & Run command
	cmd := exec.Command("ffprobe", "-v", "error", "-print_format", "json", "-show_streams", filePath)
	var output bytes.Buffer
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil {
		return "", err
	}

	// Unmarshal output 
	var res StreamStruct
	if err := json.Unmarshal(output.Bytes(), &res); err != nil {
		return "", err
	}
	fmt.Println(res.Streams[0].Width)
	fmt.Println(res.Streams[0].Height)
	// Compute and get ratio
	ratio := float64(res.Streams[0].Width) / float64(res.Streams[0].Height)
	const tolerance = 0.01
	if math.Abs(ratio-16.0/9.0) < tolerance {
		return "landscape", nil	// 16:9
	}
	if math.Abs(ratio-9.0/16.0) < tolerance {
		return "portrait", nil	//9:16
	}
	return "other", nil
}	

func processVideoForFastStart(filePath string) (string, error) {
	outputFilePath := filePath + ".processing"
	cmd := exec.Command("ffmpeg", "-i", filePath, "-c", "copy", "-movflags", "faststart", "-f", "mp4", outputFilePath)
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return outputFilePath, nil
}

