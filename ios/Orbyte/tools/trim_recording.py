#!/usr/bin/env python3
"""Trims a simulator recording to the part where Orbyte is on screen.

The home screen's wallpaper is colourful; Orbyte's screens are mostly grey,
black or white. Cuts from the first frame that differs from the blank launch
screen to the last Orbyte frame, then
writes a full-size H.264 .mov and a small looping .mp4 for the web.

Usage: trim_recording.py in.mov out-stem   (writes out-stem.mov, out-stem-600w.mp4)
Needs ffmpeg and ffprobe.
"""
import subprocess
import sys

FPS, W, H = 10, 24, 48
CALM = 40  # average channel spread; the wallpaper scores ~75, Orbyte < 20
DRAWN = 4  # mean brightness change from the launch screen


def main(src: str, stem: str) -> None:
    raw = subprocess.run(
        ["ffmpeg", "-loglevel", "error", "-i", src, "-vf", f"fps={FPS},scale={W}:{H}",
         "-f", "rawvideo", "-pix_fmt", "rgb24", "-"],
        check=True, capture_output=True).stdout
    size = W * H * 3
    frames = [raw[i:i + size] for i in range(0, len(raw) - size + 1, size)]
    luma = [[sum(f[j:j + 3]) / 3 for j in range(0, size, 3)] for f in frames]
    calm = [sum(max(f[j:j + 3]) - min(f[j:j + 3]) for j in range(0, size, 3)) / (W * H) < CALM for f in frames]
    if True not in calm:
        sys.exit("no Orbyte frames found")
    # The first calm frame is the launch screen; the clip starts once the
    # app has drawn something different from it.
    launch = luma[calm.index(True)]
    def drawn(i: int) -> bool:
        return calm[i] and sum(abs(a - b) for a, b in zip(luma[i], launch)) / len(launch) > DRAWN
    first = next((i for i in range(len(frames)) if drawn(i)), calm.index(True))
    last = len(calm) - 1 - calm[::-1].index(True)
    start = first / FPS + 0.2          # skip the first frame of drawing
    end = (last + 1) / FPS - 0.3       # stop before the app closes
    print(f"keeping {start:.1f}s to {end:.1f}s ({end - start:.1f}s)")
    common = ["ffmpeg", "-loglevel", "error", "-y", "-ss", f"{start:.2f}", "-to", f"{end:.2f}", "-i", src, "-an"]
    subprocess.run(common + ["-vf", "fps=60", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-crf", "18",
                             "-movflags", "+faststart", f"{stem}.mov"], check=True)
    subprocess.run(common + ["-vf", "scale=600:-2,fps=30", "-c:v", "libx264", "-pix_fmt", "yuv420p",
                             "-crf", "26", "-movflags", "+faststart", f"{stem}-600w.mp4"], check=True)


if __name__ == "__main__":
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    main(sys.argv[1], sys.argv[2])
