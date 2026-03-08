package main

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	videoFolder := "videos"
	speed := 1.10
	outputFile := "output.mp4"

	// 1. Read files and filter valid extensions
	files, err := os.ReadDir(videoFolder)
	if err != nil {
		log.Fatalf("Error reading directory: %v", err)
	}

	validExts := map[string]bool{".mp4": true, ".mov": true, ".mkv": true}
	var listContent strings.Builder

	for _, file := range files {
		if file.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(file.Name()))
		if validExts[ext] {
			// Format required for FFmpeg's concat demuxer: file '/absolute/path/to/file.mp4'
			absPath, _ := filepath.Abs(filepath.Join(videoFolder, file.Name()))
			// Escape single quotes in filenames for FFmpeg
			safePath := strings.ReplaceAll(absPath, "'", "'\\''")
			listContent.WriteString(fmt.Sprintf("file '%s'\n", safePath))
		}
	}

	if listContent.Len() == 0 {
		log.Fatal("No valid video files found in the 'videos' folder.")
	}

	// 2. Create a temporary text file with the list of videos
	listFile := "concat_list.txt"
	err = os.WriteFile(listFile, []byte(listContent.String()), 0644)
	if err != nil {
		log.Fatalf("Error writing list file: %v", err)
	}
	defer os.Remove(listFile) // Clean up the text file when done

	// 3. Calculate Video PTS (Presentation Time Stamp) factor
	// To speed up video by 1.10x, the timestamp factor is 1 / 1.10
	ptsFactor := 1.0 / speed

	// 4. Construct and execute the FFmpeg command
	fmt.Printf("Processing %d files. This will be much faster...\n", strings.Count(listContent.String(), "\n"))

	cmd := exec.Command("ffmpeg",
		"-y",           // Overwrite output file if it exists
		"-f", "concat", // Use the high-speed concat demuxer
		"-safe", "0", // Allow absolute paths in the list file
		"-i", listFile, // Input is our text file

		// Apply video speed (setpts) and audio speed (atempo)
		"-filter_complex", fmt.Sprintf("[0:v]setpts=%f*PTS[v];[0:a]atempo=%f[a]", ptsFactor, speed),

		"-map", "[v]", // Map the processed video
		"-map", "[a]", // Map the processed audio
		"-c:v", "libx264", // Video codec
		"-preset", "fast", // << HUGE SPEED BOOST: trades a tiny bit of file size for massive speed
		"-c:a", "aac", // Audio codec
		"-threads", "4", // Match your original thread count
		outputFile,
	)

	// Route FFmpeg's output directly to the console so you can see the progress
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	err = cmd.Run()
	if err != nil {
		log.Fatalf("\nFFmpeg process failed: %v", err)
	}

	fmt.Println("\nSuccess! Saved as", outputFile)
}
