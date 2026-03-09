# vidfuse

Merge multiple videos and optionally speed them up — locally, no uploads, no ads.

---

## What it does

- Merges all videos from a folder into one file
- Optionally speeds up playback
- Auto-detects hardware encoding (NVIDIA, Intel, AMD, Apple)
- Handles Ctrl+C gracefully — no leftover temp files

---

## Quick start

```bash
# 1. Put your videos in a folder
mkdir videos
cp clip1.mp4 clip2.mp4 clip3.mp4 videos/

# 2. Run it
go run main.go
```

That's it. You get `output.mp4`.

---

## Options

| Flag    | Default     | Description                  |
|---------|-------------|------------------------------|
| `-dir`  | `videos`    | Folder containing your videos |
| `-out`  | `output.mp4`| Output file name              |
| `-speed`| `1.10`      | Playback speed (1.0 = normal) |

### Examples

```bash
# Merge videos from a custom folder
go run main.go -dir my-clips

# Speed up 2x and save as final.mp4
go run main.go -speed 2.0 -out final.mp4

# All options together
go run main.go -dir recordings -speed 1.5 -out lecture.mp4
```

---

## Supported formats

`.mp4`, `.mov`, `.mkv`

---

## Hardware acceleration

The tool automatically picks the best available encoder:

| System         | Encoder             |
|----------------|---------------------|
| macOS          | h264_videotoolbox   |
| NVIDIA GPU     | h264_nvenc          |
| Intel GPU      | h264_qsv            |
| AMD GPU        | h264_amf            |
| Fallback       | libx264 (software)  |

No configuration needed — it just checks what's available and uses it.

---

## Requirements

- [Go](https://go.dev/dl/)
- [FFmpeg](https://ffmpeg.org/download.html) (must be in your `PATH`)

---

## Part of

[because-internet-sucks](https://github.com/shamspias/because-internet-sucks) — small local tools for tasks that shouldn't need sketchy websites.
