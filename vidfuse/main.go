package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

type Config struct {
	VideoFolder string
	OutputFile  string
	Speed       float64
}

func main() {
	// 1. Parse Command Line Flags (The "Other" Best Practice)
	var cfg Config
	flag.StringVar(&cfg.VideoFolder, "dir", "videos", "Directory containing video files")
	flag.StringVar(&cfg.OutputFile, "out", "output.mp4", "Output file name")
	flag.Float64Var(&cfg.Speed, "speed", 1.10, "Playback speed multiplier")
	flag.Parse()

	// 2. Setup Graceful Shutdown via Context
	// This intercepts Ctrl+C (SIGINT) and terminal closes (SIGTERM)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel() // Ensure resources are freed when main exits

	log.Println("Starting video processing job...")
	log.Printf("Config: Directory='%s', Speed=%.2fx, Output='%s'\n", cfg.VideoFolder, cfg.Speed, cfg.OutputFile)

	// 3. Gather video files
	files, err := getVideoFiles(cfg.VideoFolder)
	if err != nil {
		log.Fatalf("Error gathering files: %v\n", err)
	}
	if len(files) == 0 {
		log.Fatalf("No valid video files found in '%s'.\n", cfg.VideoFolder)
	}

	// 4. Create the temporary concatenation list
	listFile := "concat_list.txt"
	err = createConcatFile(files, listFile)
	if err != nil {
		log.Fatalf("Error creating concat list: %v\n", err)
	}

	// Ensure cleanup happens regardless of success, failure, or Ctrl+C
	defer func() {
		log.Println("Cleaning up temporary files...")
		os.Remove(listFile)
	}()

	// 5. Detect Hardware
	encoder := getBestEncoder(ctx)
	log.Printf("Hardware Detection -> OS: %s | Selected Encoder: %s\n", runtime.GOOS, encoder)

	// 6. Process the video using the cancellable context
	err = processVideo(ctx, cfg, listFile, encoder)
	if err != nil {
		// Check if the error was because the user cancelled the process
		if ctx.Err() != nil {
			log.Println("\n⚠️ Process interrupted cleanly by user. Exiting gracefully.")
			return
		}
		log.Fatalf("Critical error during FFmpeg processing: %v\n", err)
	}

	log.Printf("Success! Video completely rendered and saved as: %s\n", cfg.OutputFile)
}

func getVideoFiles(folder string) ([]string, error) {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil, fmt.Errorf("failed to read directory: %w", err)
	}

	validExts := map[string]bool{".mp4": true, ".mov": true, ".mkv": true}
	var validFiles []string

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(entry.Name()))
		if validExts[ext] {
			absPath, err := filepath.Abs(filepath.Join(folder, entry.Name()))
			if err != nil {
				return nil, fmt.Errorf("failed to get absolute path: %w", err)
			}
			validFiles = append(validFiles, absPath)
		}
	}
	return validFiles, nil
}

func createConcatFile(files []string, outputPath string) error {
	var builder strings.Builder
	for _, file := range files {
		safePath := strings.ReplaceAll(file, "'", "'\\''")
		builder.WriteString(fmt.Sprintf("file '%s'\n", safePath))
	}
	return os.WriteFile(outputPath, []byte(builder.String()), 0644)
}

// Pass context here too, just in case the user cancels right as it's checking hardware
func getBestEncoder(ctx context.Context) string {
	cmd := exec.CommandContext(ctx, "ffmpeg", "-encoders")
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()

	if err != nil {
		return "libx264"
	}

	encoders := out.String()
	if runtime.GOOS == "darwin" && strings.Contains(encoders, "h264_videotoolbox") {
		return "h264_videotoolbox"
	} else if strings.Contains(encoders, "h264_nvenc") {
		return "h264_nvenc"
	} else if strings.Contains(encoders, "h264_qsv") {
		return "h264_qsv"
	} else if strings.Contains(encoders, "h264_amf") {
		return "h264_amf"
	}
	return "libx264"
}

func processVideo(ctx context.Context, cfg Config, listFile string, encoder string) error {
	ptsFactor := 1.0 / cfg.Speed

	args := []string{
		"-y",
		"-f", "concat",
		"-safe", "0",
		"-i", listFile,
		"-filter_complex", fmt.Sprintf("[0:v]setpts=%f*PTS[v];[0:a]atempo=%f[a]", ptsFactor, cfg.Speed),
		"-map", "[v]",
		"-map", "[a]",
		"-c:v", encoder,
	}

	if encoder != "libx264" {
		args = append(args, "-b:v", "5000k")
	}
	args = append(args, "-c:a", "aac", cfg.OutputFile)

	// exec.CommandContext binds the FFmpeg process to our Go context.
	// If the context is cancelled, Go automatically kills FFmpeg safely.
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)

	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	return cmd.Run()
}
