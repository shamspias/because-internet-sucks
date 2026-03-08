# vidfuse

Because simple video tasks shouldn't require uploading files to shady websites full of ads.

**vidfuse** is a small tool that merges multiple videos and optionally speeds them up in one pass using **FFmpeg**.

No ads.
No file uploads.
No waiting in some random browser tab.

Just run it locally and get your output.

---

## Why this exists

Sometimes you just want to:

* merge a few clips
* slightly speed them up
* export one clean video

Most websites that claim to do this are slow, full of ads, or suspicious.

So this tool exists because **the internet sucks sometimes**.

---

## Features

* Merge multiple videos
* Optional speed adjustment
* Works with `.mp4`, `.mov`, `.mkv`
* Uses **FFmpeg** for fast processing
* Simple folder-based workflow

---

## How it works

1. Put your video files inside the `videos/` folder
2. Run the tool
3. Get `output.mp4`

---

## Example

Input folder:

```
videos/
  clip1.mp4
  clip2.mp4
  clip3.mp4
```

Command:

```
go run main.go
```

Output:

```
output.mp4
```

---

## Requirements

* **FFmpeg**
* **Go**

Make sure FFmpeg is installed and available in your system `PATH`.

---

## Use case

Typical situations this solves:

* Combine multiple clips into one
* Speed up lecture recordings
* Merge screen recordings
* Prepare videos quickly without opening a heavy editor

---

## Part of

This tool lives inside the **because-internet-sucks** collection — small utilities for everyday tasks that shouldn't
require sketchy online tools.
