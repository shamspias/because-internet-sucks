package main

import (
	"context"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kkdai/youtube/v2"
)

//go:embed web/index.html
var webFS embed.FS

type Job struct {
	ID           string    `json:"id"`
	URL          string    `json:"url"`
	VideoTitle   string    `json:"video_title"`
	Mode         string    `json:"mode"`
	Quality      string    `json:"quality"`
	OutputFormat string    `json:"output_format"`
	Status       string    `json:"status"`
	Progress     float64   `json:"progress"`
	ProgressText string    `json:"progress_text"`
	Filename     string    `json:"filename"`
	FileSize     int64     `json:"file_size"`
	TotalSize    int64     `json:"total_size"`
	Error        string    `json:"error,omitempty"`
	Note         string    `json:"note,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

type VideoInfo struct {
	Title     string       `json:"title"`
	Duration  float64      `json:"duration"`
	Thumbnail string       `json:"thumbnail"`
	Author    string       `json:"author"`
	Streams   []StreamInfo `json:"streams"`
	HasFFmpeg bool         `json:"has_ffmpeg"`
}

type StreamInfo struct {
	ItagNo   int    `json:"itag"`
	Quality  string `json:"quality"`
	Label    string `json:"label"`
	MimeType string `json:"mime_type"`
	Size     int64  `json:"size"`
	Type     string `json:"type"`
	Bitrate  int    `json:"bitrate"`
}

var (
	jobs      = make(map[string]*Job)
	jobOrder  []string
	jobsMu    sync.RWMutex
	jobIDCtr  int
	outputDir string
	hasFFmpeg bool
)

func main() {
	port := flag.String("port", "8642", "Port to run the server on")
	flag.StringVar(&outputDir, "out", "downloads", "Output directory for downloaded files")
	flag.Parse()

	os.MkdirAll(outputDir, 0755)

	if _, err := exec.LookPath("ffmpeg"); err == nil {
		hasFFmpeg = true
		log.Println("ffmpeg detected — HD video + mp3/wav enabled")
	} else {
		log.Println("ffmpeg not found — progressive streams only")
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		data, _ := webFS.ReadFile("web/index.html")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(data)
	})
	mux.HandleFunc("/api/info", handleInfo)
	mux.HandleFunc("/api/download", handleDownload)
	mux.HandleFunc("/api/jobs", handleJobs)
	mux.HandleFunc("/api/jobs/delete", handleDeleteJobs)
	mux.Handle("/files/", http.StripPrefix("/files/", http.FileServer(http.Dir(outputDir))))

	server := &http.Server{Addr: ":" + *port, Handler: mux}
	go func() {
		<-ctx.Done()
		log.Println("\nShutting down...")
		sc, c := context.WithTimeout(context.Background(), 5*time.Second)
		defer c()
		server.Shutdown(sc)
	}()

	fmt.Printf("\n  yt-grab running on http://localhost:%s\n", *port)
	fmt.Printf("  Downloads: ./%s\n\n", outputDir)

	if err := server.ListenAndServe(); err != http.ErrServerClosed {
		log.Fatalf("Server error: %v", err)
	}
}

// ─── YouTube helpers ────────────────────────────────────────────────

func extractVideoID(raw string) (string, error) {
	re := regexp.MustCompile(`(?:youtube\.com\/watch\?v=|youtu\.be\/|youtube\.com\/embed\/|youtube\.com\/shorts\/)([a-zA-Z0-9_-]{11})`)
	if m := re.FindStringSubmatch(raw); len(m) > 1 {
		return m[1], nil
	}
	if ok, _ := regexp.MatchString(`^[a-zA-Z0-9_-]{11}$`, raw); ok {
		return raw, nil
	}
	return "", fmt.Errorf("invalid YouTube URL")
}

// freshVideo fetches video metadata with a fresh client each time
func freshVideo(videoID string) (*youtube.Video, *youtube.Client, error) {
	c := &youtube.Client{HTTPClient: &http.Client{Timeout: 5 * time.Minute}}
	v, err := c.GetVideo(videoID)
	return v, c, err
}

// tryStream tries to get a stream. Returns nil,0,nil if 403 (meaning: skip, not fatal)
func tryStream(client *youtube.Client, video *youtube.Video, format *youtube.Format) (io.ReadCloser, int64, error) {
	stream, size, err := client.GetStream(video, format)
	if err != nil {
		if strings.Contains(err.Error(), "403") {
			return nil, 0, nil // signal: this stream is blocked, try another
		}
		return nil, 0, err // actual error
	}
	return stream, size, nil
}

// tryAnyStream tries every format in the list until one works. Returns the working format too.
func tryAnyStream(client *youtube.Client, video *youtube.Video, formats []*youtube.Format) (io.ReadCloser, int64, *youtube.Format, error) {
	for _, f := range formats {
		stream, size, err := tryStream(client, video, f)
		if err != nil {
			return nil, 0, nil, err
		}
		if stream != nil {
			return stream, size, f, nil
		}
		// 403 → try next
	}
	return nil, 0, nil, nil // all blocked
}

// tryWithFreshClient re-fetches video info and tries all matching formats
func tryWithFreshClient(videoID string, filterFn func(*youtube.Format) bool) (io.ReadCloser, int64, *youtube.Format, *youtube.Client, *youtube.Video, error) {
	video, client, err := freshVideo(videoID)
	if err != nil {
		return nil, 0, nil, nil, nil, err
	}

	var targets []*youtube.Format
	for i := range video.Formats {
		if filterFn(&video.Formats[i]) {
			targets = append(targets, &video.Formats[i])
		}
	}

	stream, size, fmt, err := tryAnyStream(client, video, targets)
	return stream, size, fmt, client, video, err
}

// ─── Format pickers (just pick, don't download) ────────────────────

type ranked struct {
	f *youtube.Format
	v int // sort value (height for video, bitrate for audio)
}

func sortedFormats(formats youtube.FormatList, filter func(*youtube.Format) bool, getValue func(*youtube.Format) int) []ranked {
	var rs []ranked
	for i := range formats {
		f := &formats[i]
		if filter(f) {
			rs = append(rs, ranked{f: f, v: getValue(f)})
		}
	}
	sort.Slice(rs, func(i, j int) bool { return rs[i].v > rs[j].v })
	return rs
}

func pickByQuality(rs []ranked, quality string) []*youtube.Format {
	if len(rs) == 0 {
		return nil
	}
	// Return ordered list: preferred first, then all others as fallback
	var result []*youtube.Format
	var idx int
	switch quality {
	case "low":
		idx = len(rs) - 1
	case "medium":
		idx = len(rs) / 2
	default:
		idx = 0
	}
	result = append(result, rs[idx].f)
	for i, r := range rs {
		if i != idx {
			result = append(result, r.f)
		}
	}
	return result
}

func progressiveFormats(formats youtube.FormatList, quality string) []*youtube.Format {
	rs := sortedFormats(formats,
		func(f *youtube.Format) bool {
			return f.AudioChannels > 0 && strings.Contains(f.MimeType, "video") && f.QualityLabel != ""
		},
		func(f *youtube.Format) int { return parseHeight(f.QualityLabel) },
	)
	return pickByQuality(rs, quality)
}

func videoOnlyFormats(formats youtube.FormatList, quality string) []*youtube.Format {
	rs := sortedFormats(formats,
		func(f *youtube.Format) bool {
			return f.AudioChannels == 0 && strings.Contains(f.MimeType, "video") && f.QualityLabel != ""
		},
		func(f *youtube.Format) int { return parseHeight(f.QualityLabel) },
	)
	return pickByQuality(rs, quality)
}

func audioFormats(formats youtube.FormatList, quality string) []*youtube.Format {
	rs := sortedFormats(formats,
		func(f *youtube.Format) bool { return strings.Contains(f.MimeType, "audio") },
		func(f *youtube.Format) int { return f.Bitrate },
	)
	return pickByQuality(rs, quality)
}

// ─── API handlers ───────────────────────────────────────────────────

func handleInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", 405)
		return
	}
	var req struct {
		URL string `json:"url"`
	}
	json.NewDecoder(r.Body).Decode(&req)

	vid, err := extractVideoID(req.URL)
	if err != nil {
		jsonError(w, "Invalid YouTube URL", 400)
		return
	}

	video, _, err := freshVideo(vid)
	if err != nil {
		jsonError(w, fmt.Sprintf("Could not fetch video: %v", err), 400)
		return
	}

	info := VideoInfo{Title: video.Title, Duration: video.Duration.Seconds(), Author: video.Author, HasFFmpeg: hasFFmpeg}
	if len(video.Thumbnails) > 0 {
		info.Thumbnail = video.Thumbnails[len(video.Thumbnails)-1].URL
	}

	seen := map[string]bool{}
	for _, f := range video.Formats {
		si := StreamInfo{ItagNo: f.ItagNo, MimeType: f.MimeType, Size: f.ContentLength, Bitrate: f.Bitrate}
		hv := strings.Contains(f.MimeType, "video")
		ha := f.AudioChannels > 0
		if hv && ha {
			si.Type = "video+audio"
			si.Quality = f.QualityLabel
			si.Label = f.QualityLabel + " (progressive)"
		} else if hv {
			si.Type = "video-only"
			si.Quality = f.QualityLabel
			si.Label = f.QualityLabel + " (adaptive)"
		} else if ha {
			si.Type = "audio"
			abr := f.Bitrate / 1000
			codec := "unknown"
			if strings.Contains(f.MimeType, "opus") {
				codec = "opus"
			} else if strings.Contains(f.MimeType, "mp4a") {
				codec = "aac"
			}
			si.Quality = fmt.Sprintf("%dkbps", abr)
			si.Label = fmt.Sprintf("%dkbps %s", abr, codec)
		}
		key := fmt.Sprintf("%s-%d", si.Type, si.ItagNo)
		if !seen[key] && si.Quality != "" {
			seen[key] = true
			info.Streams = append(info.Streams, si)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(info)
}

func handleDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", 405)
		return
	}
	var req struct {
		URL          string `json:"url"`
		Mode         string `json:"mode"`
		Quality      string `json:"quality"`
		OutputFormat string `json:"output_format"`
	}
	json.NewDecoder(r.Body).Decode(&req)
	if req.URL == "" {
		jsonError(w, "URL is required", 400)
		return
	}
	if req.Mode == "" {
		req.Mode = "video"
	}
	if req.Quality == "" {
		req.Quality = "high"
	}
	if req.OutputFormat == "" {
		if req.Mode == "audio" {
			req.OutputFormat = "m4a"
		} else {
			req.OutputFormat = "mp4"
		}
	}

	if (req.OutputFormat == "mp3" || req.OutputFormat == "wav") && !hasFFmpeg {
		jsonError(w, fmt.Sprintf(".%s needs ffmpeg", req.OutputFormat), 400)
		return
	}

	jobsMu.Lock()
	jobIDCtr++
	id := fmt.Sprintf("job_%d", jobIDCtr)
	job := &Job{ID: id, URL: req.URL, Mode: req.Mode, Quality: req.Quality, OutputFormat: req.OutputFormat, Status: "queued", CreatedAt: time.Now()}
	jobs[id] = job
	jobOrder = append(jobOrder, id)
	jobsMu.Unlock()

	go runDownload(job)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(job)
}

func handleJobs(w http.ResponseWriter, r *http.Request) {
	jobID := r.URL.Query().Get("id")
	jobsMu.RLock()
	defer jobsMu.RUnlock()
	if jobID != "" {
		if j, ok := jobs[jobID]; ok {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(j)
			return
		}
		jsonError(w, "Not found", 404)
		return
	}
	all := make([]*Job, 0, len(jobOrder))
	for _, id := range jobOrder {
		if j, ok := jobs[id]; ok {
			all = append(all, j)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(all)
}

func handleDeleteJobs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", 405)
		return
	}
	var req struct {
		IDs         []string `json:"ids"`
		All         bool     `json:"all"`
		DeleteFiles bool     `json:"delete_files"`
	}
	json.NewDecoder(r.Body).Decode(&req)

	jobsMu.Lock()
	defer jobsMu.Unlock()
	toDelete := req.IDs
	if req.All {
		toDelete = nil
		for id := range jobs {
			toDelete = append(toDelete, id)
		}
	}

	dc, fc := 0, 0
	for _, id := range toDelete {
		j, ok := jobs[id]
		if !ok || j.Status == "downloading" || j.Status == "converting" {
			continue
		}
		if req.DeleteFiles && j.Filename != "" {
			if os.Remove(filepath.Join(outputDir, j.Filename)) == nil {
				fc++
			}
		}
		delete(jobs, id)
		dc++
	}
	newOrder := make([]string, 0)
	for _, id := range jobOrder {
		if _, ok := jobs[id]; ok {
			newOrder = append(newOrder, id)
		}
	}
	jobOrder = newOrder

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]int{"deleted": dc, "files_deleted": fc})
}

// ─── Core download logic with fallback chain ────────────────────────

func runDownload(job *Job) {
	setStatus(job, "downloading", "fetching video info...")

	videoID, err := extractVideoID(job.URL)
	if err != nil {
		setJobError(job, "Invalid URL")
		return
	}

	video, client, err := freshVideo(videoID)
	if err != nil {
		setJobError(job, fmt.Sprintf("Cannot access video: %v", err))
		return
	}
	upd(job, func(j *Job) { j.VideoTitle = video.Title })

	if job.Mode == "audio" {
		downloadAudio(job, videoID, video, client)
	} else {
		downloadVideo(job, videoID, video, client)
	}
}

func downloadAudio(job *Job, videoID string, video *youtube.Video, client *youtube.Client) {
	safeTitle := sanitizeFilename(video.Title)
	needsConvert := (job.OutputFormat == "mp3" || job.OutputFormat == "wav") && hasFFmpeg

	// ── STEP 1: Try audio-only streams ──
	setStatus(job, "downloading", "trying audio streams...")
	audioFmts := audioFormats(video.Formats, job.Quality)

	stream, size, usedFmt, err := tryAnyStream(client, video, audioFmts)
	if err != nil {
		setJobError(job, fmt.Sprintf("Error: %v", err))
		return
	}

	if stream == nil {
		// All audio streams returned 403. Try with fresh client.
		log.Printf("[%s] All audio streams blocked, re-fetching with fresh client...", job.ID)
		setStatus(job, "downloading", "retrying audio streams...")

		stream, size, usedFmt, client, video, err = tryWithFreshClient(videoID,
			func(f *youtube.Format) bool { return strings.Contains(f.MimeType, "audio") },
		)
		if err != nil {
			setJobError(job, fmt.Sprintf("Error: %v", err))
			return
		}
	}

	if stream == nil {
		// ── STEP 2: Audio streams all blocked → download progressive + extract audio ──
		log.Printf("[%s] All audio streams blocked, falling back to progressive stream", job.ID)

		if hasFFmpeg {
			setStatus(job, "downloading", "audio blocked → downloading video to extract audio...")
			downloadProgressiveAndExtractAudio(job, videoID, video, client, safeTitle)
		} else {
			// No ffmpeg: download progressive as-is, user gets video+audio file
			setStatus(job, "downloading", "audio blocked → downloading combined stream...")
			downloadProgressiveAsFallback(job, videoID, video, client, safeTitle, "audio streams blocked, saved as video+audio")
		}
		return
	}

	// ── Got an audio stream! Download it. ──
	if size > 0 {
		upd(job, func(j *Job) { j.TotalSize = size })
	}
	if usedFmt.ContentLength > 0 && size == 0 {
		upd(job, func(j *Job) { j.TotalSize = usedFmt.ContentLength })
	}

	ext := getExtension(usedFmt.MimeType)
	setStatus(job, "downloading", "downloading audio...")

	var savePath string
	if needsConvert {
		savePath = tmpPath(ext)
	} else {
		savePath = uniquePath(filepath.Join(outputDir, safeTitle+"_audio."+ext))
	}

	if err := downloadToFile(job, stream, savePath, 0, 95); err != nil {
		stream.Close()
		os.Remove(savePath)
		// If download itself 403'd mid-stream, fall back to progressive
		if strings.Contains(err.Error(), "403") {
			log.Printf("[%s] Audio stream died mid-download, falling back to progressive", job.ID)
			if hasFFmpeg {
				downloadProgressiveAndExtractAudio(job, videoID, video, client, safeTitle)
			} else {
				downloadProgressiveAsFallback(job, videoID, video, client, safeTitle, "audio failed, saved as video+audio")
			}
			return
		}
		setJobError(job, err.Error())
		return
	}
	stream.Close()

	if needsConvert {
		finishWithConversion(job, savePath, safeTitle, job.OutputFormat)
	} else {
		finishDone(job, savePath, "")
	}
}

func downloadVideo(job *Job, videoID string, video *youtube.Video, client *youtube.Client) {
	safeTitle := sanitizeFilename(video.Title)

	// ── With FFmpeg: try adaptive (HD) first, then fall back to progressive ──
	if hasFFmpeg && job.Quality != "low" {
		setStatus(job, "downloading", "trying HD video stream...")

		videoFmts := videoOnlyFormats(video.Formats, job.Quality)
		vStream, vSize, vFmt, err := tryAnyStream(client, video, videoFmts)
		if err != nil {
			setJobError(job, fmt.Sprintf("Error: %v", err))
			return
		}

		if vStream == nil {
			// Try fresh client
			log.Printf("[%s] Adaptive video blocked, trying fresh client...", job.ID)
			vStream, vSize, vFmt, client, video, err = tryWithFreshClient(videoID,
				func(f *youtube.Format) bool {
					return f.AudioChannels == 0 && strings.Contains(f.MimeType, "video") && f.QualityLabel != ""
				},
			)
			if err != nil {
				setJobError(job, fmt.Sprintf("Error: %v", err))
				return
			}
		}

		if vStream != nil {
			// Got HD video! Now get audio and mux.
			result := downloadAdaptiveAndMux(job, videoID, video, client, vStream, vSize, vFmt, safeTitle)
			if result {
				return
			} // success
			// If mux path failed, fall through to progressive
			log.Printf("[%s] Adaptive path failed, falling back to progressive", job.ID)
		} else {
			log.Printf("[%s] All adaptive video blocked, falling back to progressive", job.ID)
		}
	}

	// ── Progressive fallback (always works) ──
	downloadProgressiveAsFallback(job, videoID, video, client, safeTitle, "")
}

// downloadAdaptiveAndMux: download video-only + audio, mux with ffmpeg. Returns true on success.
func downloadAdaptiveAndMux(job *Job, videoID string, video *youtube.Video, client *youtube.Client,
	vStream io.ReadCloser, vSize int64, vFmt *youtube.Format, safeTitle string) bool {

	if vSize > 0 {
		upd(job, func(j *Job) { j.TotalSize = vSize })
	}

	tmpV := tmpPath(getExtension(vFmt.MimeType))
	setStatus(job, "downloading", fmt.Sprintf("downloading %s video...", vFmt.QualityLabel))

	if err := downloadToFile(job, vStream, tmpV, 0, 60); err != nil {
		vStream.Close()
		os.Remove(tmpV)
		if strings.Contains(err.Error(), "403") {
			return false
		} // signal: fall back
		setJobError(job, err.Error())
		return true // real error, don't retry
	}
	vStream.Close()

	// Now get audio
	setStatus(job, "downloading", "downloading audio for mux...")
	audioFmts := audioFormats(video.Formats, "high")
	aStream, aSize, aFmt, err := tryAnyStream(client, video, audioFmts)
	if err != nil {
		os.Remove(tmpV)
		setJobError(job, err.Error())
		return true
	}

	if aStream == nil {
		// Try fresh client for audio
		aStream, aSize, aFmt, _, _, err = tryWithFreshClient(videoID,
			func(f *youtube.Format) bool { return strings.Contains(f.MimeType, "audio") },
		)
		if err != nil {
			os.Remove(tmpV)
			setJobError(job, err.Error())
			return true
		}
	}

	if aStream == nil {
		// Can't get audio → mux video with no audio? No, just fall back to progressive
		os.Remove(tmpV)
		return false
	}

	if aSize > 0 {
		upd(job, func(j *Job) { j.TotalSize = vSize + aSize })
	}

	tmpA := tmpPath(getExtension(aFmt.MimeType))
	if err := downloadToFile(job, aStream, tmpA, 60, 85); err != nil {
		aStream.Close()
		os.Remove(tmpV)
		os.Remove(tmpA)
		if strings.Contains(err.Error(), "403") {
			return false
		}
		setJobError(job, err.Error())
		return true
	}
	aStream.Close()

	// Mux
	setStatus(job, "converting", "muxing video + audio...")
	ext := job.OutputFormat
	if ext == "" {
		ext = "mp4"
	}
	finalPath := uniquePath(filepath.Join(outputDir, safeTitle+"."+ext))

	if err := muxFFmpeg(tmpV, tmpA, finalPath, ext); err != nil {
		os.Remove(tmpV)
		os.Remove(tmpA)
		os.Remove(finalPath)
		// Mux failed → fall back
		log.Printf("[%s] Mux failed: %v, falling back to progressive", job.ID, err)
		return false
	}
	os.Remove(tmpV)
	os.Remove(tmpA)

	info, _ := os.Stat(finalPath)
	upd(job, func(j *Job) {
		j.Status = "done"
		j.Progress = 100
		j.Filename = filepath.Base(finalPath)
		j.ProgressText = ""
		j.Note = vFmt.QualityLabel + " (HD muxed)"
		if info != nil {
			j.FileSize = info.Size()
		}
	})
	return true
}

// downloadProgressiveAsFallback: reliable fallback that should always work
func downloadProgressiveAsFallback(job *Job, videoID string, video *youtube.Video, client *youtube.Client, safeTitle, note string) {
	setStatus(job, "downloading", "downloading combined stream...")

	progFmts := progressiveFormats(video.Formats, job.Quality)
	stream, size, usedFmt, err := tryAnyStream(client, video, progFmts)
	if err != nil {
		setJobError(job, fmt.Sprintf("Error: %v", err))
		return
	}

	if stream == nil {
		// Even progressive blocked?! Try fresh client.
		log.Printf("[%s] Progressive also blocked, last resort: fresh client + all progressive", job.ID)
		stream, size, usedFmt, _, _, err = tryWithFreshClient(videoID,
			func(f *youtube.Format) bool {
				return f.AudioChannels > 0 && strings.Contains(f.MimeType, "video")
			},
		)
		if err != nil {
			setJobError(job, fmt.Sprintf("Error: %v", err))
			return
		}
	}

	if stream == nil {
		setJobError(job, "YouTube is blocking all streams for this video. Try again in a few minutes.")
		return
	}

	if size > 0 {
		upd(job, func(j *Job) { j.TotalSize = size })
	}
	if usedFmt.ContentLength > 0 && size == 0 {
		upd(job, func(j *Job) { j.TotalSize = usedFmt.ContentLength })
	}

	ext := getExtension(usedFmt.MimeType)
	savePath := uniquePath(filepath.Join(outputDir, safeTitle+"."+ext))

	if err := downloadToFile(job, stream, savePath, 0, 100); err != nil {
		stream.Close()
		os.Remove(savePath)
		setJobError(job, err.Error())
		return
	}
	stream.Close()

	qualNote := ""
	if usedFmt.QualityLabel != "" {
		qualNote = usedFmt.QualityLabel
	}
	if note != "" {
		if qualNote != "" {
			qualNote += " — "
		}
		qualNote += note
	}
	upd(job, func(j *Job) {
		j.Status = "done"
		j.Progress = 100
		j.ProgressText = ""
		j.Filename = filepath.Base(savePath)
		j.Note = qualNote
	})
}

// downloadProgressiveAndExtractAudio: download progressive → extract audio with ffmpeg
func downloadProgressiveAndExtractAudio(job *Job, videoID string, video *youtube.Video, client *youtube.Client, safeTitle string) {
	setStatus(job, "downloading", "downloading video to extract audio...")

	progFmts := progressiveFormats(video.Formats, "high")
	stream, size, usedFmt, err := tryAnyStream(client, video, progFmts)
	if err != nil {
		setJobError(job, fmt.Sprintf("Error: %v", err))
		return
	}

	if stream == nil {
		stream, size, usedFmt, _, _, err = tryWithFreshClient(videoID,
			func(f *youtube.Format) bool {
				return f.AudioChannels > 0 && strings.Contains(f.MimeType, "video")
			},
		)
		if err != nil {
			setJobError(job, fmt.Sprintf("Error: %v", err))
			return
		}
	}

	if stream == nil {
		setJobError(job, "All streams blocked. Try again in a few minutes.")
		return
	}

	if size > 0 {
		upd(job, func(j *Job) { j.TotalSize = size })
	}

	tmpFile := tmpPath(getExtension(usedFmt.MimeType))
	if err := downloadToFile(job, stream, tmpFile, 0, 85); err != nil {
		stream.Close()
		os.Remove(tmpFile)
		setJobError(job, err.Error())
		return
	}
	stream.Close()

	// Extract audio
	outFmt := job.OutputFormat
	if outFmt == "" || outFmt == "weba" || outFmt == "m4a" {
		outFmt = "m4a"
	} // default for extracted audio
	finishWithConversion(job, tmpFile, safeTitle+"_audio", outFmt)
}

// ─── Download + file helpers ────────────────────────────────────────

func downloadToFile(job *Job, reader io.Reader, path string, pctStart, pctEnd float64) error {
	file, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("cannot create file: %v", err)
	}
	defer file.Close()

	var dl int64
	buf := make([]byte, 64*1024)
	for {
		n, readErr := reader.Read(buf)
		if n > 0 {
			if _, e := file.Write(buf[:n]); e != nil {
				return fmt.Errorf("write error: %v", e)
			}
			dl += int64(n)
			upd(job, func(j *Job) {
				j.FileSize = dl
				total := j.TotalSize
				if total > 0 {
					ratio := float64(dl) / float64(total)
					if ratio > 1 {
						ratio = 1
					}
					j.Progress = pctStart + ratio*(pctEnd-pctStart)
				}
				j.ProgressText = fmt.Sprintf("%s / %s", fmtBytes(dl), fmtBytes(total))
			})
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return fmt.Errorf("download error: %v", readErr)
		}
	}
	return nil
}

func finishWithConversion(job *Job, tmpFile, baseName, outFmt string) {
	setStatus(job, "converting", "converting to ."+outFmt+"...")

	finalPath := uniquePath(filepath.Join(outputDir, baseName+"."+outFmt))
	var args []string
	switch outFmt {
	case "mp3":
		args = []string{"-i", tmpFile, "-vn", "-acodec", "libmp3lame", "-q:a", "0", "-y", finalPath}
	case "wav":
		args = []string{"-i", tmpFile, "-vn", "-acodec", "pcm_s16le", "-ar", "44100", "-y", finalPath}
	case "m4a":
		args = []string{"-i", tmpFile, "-vn", "-acodec", "copy", "-y", finalPath}
	default:
		args = []string{"-i", tmpFile, "-vn", "-y", finalPath}
	}

	output, err := exec.Command("ffmpeg", args...).CombinedOutput()
	os.Remove(tmpFile)
	if err != nil {
		os.Remove(finalPath)
		setJobError(job, fmt.Sprintf("Conversion failed: %v — %s", err, lastLines(string(output), 3)))
		return
	}

	info, _ := os.Stat(finalPath)
	upd(job, func(j *Job) {
		j.Status = "done"
		j.Progress = 100
		j.ProgressText = ""
		j.Filename = filepath.Base(finalPath)
		j.Note = "converted to " + outFmt
		if info != nil {
			j.FileSize = info.Size()
		}
	})
}

func finishDone(job *Job, path, note string) {
	info, _ := os.Stat(path)
	upd(job, func(j *Job) {
		j.Status = "done"
		j.Progress = 100
		j.ProgressText = ""
		j.Filename = filepath.Base(path)
		j.Note = note
		if info != nil {
			j.FileSize = info.Size()
		}
	})
}

func muxFFmpeg(videoPath, audioPath, outPath, ext string) error {
	args := []string{"-i", videoPath, "-i", audioPath, "-c:v", "copy", "-c:a", "copy", "-y"}
	if ext == "mp4" {
		args = append(args, "-movflags", "+faststart")
	}
	args = append(args, outPath)
	output, err := exec.Command("ffmpeg", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, lastLines(string(output), 3))
	}
	return nil
}

// ─── Utility ────────────────────────────────────────────────────────

func upd(job *Job, fn func(*Job))     { jobsMu.Lock(); fn(job); jobsMu.Unlock() }
func setStatus(j *Job, s, txt string) { upd(j, func(j *Job) { j.Status = s; j.ProgressText = txt }) }
func setJobError(j *Job, msg string) {
	upd(j, func(j *Job) { j.Status = "error"; j.Error = msg; j.ProgressText = "" })
}

func tmpPath(ext string) string {
	return filepath.Join(outputDir, fmt.Sprintf(".tmp_%d.%s", time.Now().UnixNano(), ext))
}

func parseHeight(ql string) int {
	re := regexp.MustCompile(`(\d+)p`)
	if m := re.FindStringSubmatch(ql); len(m) > 1 {
		var h int
		fmt.Sscanf(m[1], "%d", &h)
		return h
	}
	return 0
}

func getExtension(mime string) string {
	m := strings.ToLower(mime)
	switch {
	case strings.Contains(m, "video/mp4"):
		return "mp4"
	case strings.Contains(m, "video/webm"):
		return "webm"
	case strings.Contains(m, "audio/mp4"):
		return "m4a"
	case strings.Contains(m, "audio/webm"):
		return "weba"
	default:
		return "mp4"
	}
}

func sanitizeFilename(name string) string {
	name = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]`).ReplaceAllString(name, "_")
	name = strings.TrimSpace(name)
	if len(name) > 180 {
		name = name[:180]
	}
	if name == "" {
		name = "download"
	}
	return name
}

func uniquePath(path string) string {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return path
	}
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(path, ext)
	for i := 1; i < 1000; i++ {
		c := fmt.Sprintf("%s_%d%s", base, i, ext)
		if _, err := os.Stat(c); os.IsNotExist(err) {
			return c
		}
	}
	return path
}

func fmtBytes(b int64) string {
	if b <= 0 {
		return "?"
	}
	if b < 1024 {
		return fmt.Sprintf("%d B", b)
	}
	if b < 1<<20 {
		return fmt.Sprintf("%.0f KB", float64(b)/1024)
	}
	if b < 1<<30 {
		return fmt.Sprintf("%.1f MB", float64(b)/(1<<20))
	}
	return fmt.Sprintf("%.2f GB", float64(b)/(1<<30))
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) <= n {
		return strings.TrimSpace(s)
	}
	return strings.Join(lines[len(lines)-n:], "\n")
}

func jsonError(w http.ResponseWriter, msg string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
