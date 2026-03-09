# yt-grab

Download YouTube videos and audio from a clean local web UI — pure Go, single binary.

---

## What it does

- Download videos as `.mp4` or `.webm`
- Extract audio as `.m4a` or `.weba` (native — no extra tools)
- Convert audio to `.mp3` or `.wav` (if ffmpeg installed)
- **HD video** (720p, 1080p+) with ffmpeg — downloads video + audio separately and muxes automatically
- Without ffmpeg: progressive streams only (~360p)
- Estimated file size shown before downloading
- Real-time progress: `12.4 MB / 45.2 MB`
- Quality picker: best, medium, smallest
- Download history with multi-select, delete, clear all
- Option to delete downloaded files from disk

---

## Quick start

```bash
cd yt-grab
go mod tidy
go run main.go
```

Open [http://localhost:8642](http://localhost:8642). Paste. Pick. Download.

---

## With or without FFmpeg

| Feature            | Without FFmpeg | With FFmpeg       |
|--------------------|----------------|-------------------|
| Video quality      | ~360p          | up to 4K          |
| Video formats      | mp4, webm      | mp4, webm         |
| Audio formats      | m4a, weba      | m4a, weba, mp3, wav |
| How it works       | Single stream  | Video + audio muxed |

Install ffmpeg for the full experience, but everything works without it too.

---

## Build a binary

```bash
go build -o yt-grab .
./yt-grab
```

Cross-compile:

```bash
GOOS=linux   GOARCH=amd64 go build -o yt-grab-linux .
GOOS=windows GOARCH=amd64 go build -o yt-grab.exe .
GOOS=darwin  GOARCH=arm64 go build -o yt-grab-mac .
```

---

## Options

| Flag    | Default     | Description                     |
|---------|-------------|---------------------------------|
| `-port` | `8642`      | Port for the web server         |
| `-out`  | `downloads` | Folder to save downloaded files |

---

## Requirements

- [Go](https://go.dev/dl/) (to build)
- [FFmpeg](https://ffmpeg.org/download.html) (optional — for HD video + mp3/wav)

---

## Part of

[because-internet-sucks](https://github.com/the-wandering-algorithm/because-internet-sucks) — small local tools for tasks that shouldn't need sketchy websites.
