"""Media extraction for the reel inbox.

The Go daemon shells out to this module: it downloads one link with yt-dlp,
transcribes video audio with faster-whisper, OCRs carousel images and video
keyframes, and writes a deterministic JSON document. Heavy imports are lazy
so the module compiles and --help works without the media stack installed.
"""

from __future__ import annotations

import argparse
import datetime as _dt
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile

URL_RE = re.compile(r"^https?://", re.I)


class LoginWall(Exception):
    """Instagram wants a signed-in session (or a cookie file)."""


def data_dir() -> str:
    return os.environ.get("REEL_INBOX_DATA") or os.path.join(
        os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "data"
    )


def cookies_path() -> str | None:
    path = os.path.join(data_dir(), "cookies.txt")
    return path if os.path.exists(path) else None


def whisper_model() -> str:
    return os.environ.get("WHISPER_MODEL", "base")


def _clean(value) -> str:
    return re.sub(r"\s+", " ", str(value or "")).strip()


def download(url: str, workdir: str) -> dict:
    """Download one link and return the yt-dlp info dict."""
    import yt_dlp  # lazy: only needed when a link actually arrives

    opts = {
        "outtmpl": os.path.join(workdir, "%(id)s.%(ext)s"),
        "quiet": True,
        "no_warnings": True,
        "noplaylist": True,
        "restrictfilenames": True,
    }
    cookie = cookies_path()
    if cookie:
        opts["cookiefile"] = cookie
    try:
        with yt_dlp.YoutubeDL(opts) as ydl:
            info = ydl.extract_info(url, download=True)
    except Exception as exc:  # yt_dlp.utils.DownloadError and friends
        message = str(exc).lower()
        if any(word in message for word in ("login", "checkpoint", "cookies", "rate-limit", "sign in")):
            raise LoginWall(str(exc)) from exc
        raise
    if info and info.get("_type") == "playlist":
        entries = [e for e in info.get("entries") or [] if e]
        if entries:
            info = dict(info)
            info["entries"] = entries
    return info or {}


def downloaded_files(info: dict, workdir: str) -> list[str]:
    files: list[str] = []

    def walk(entry: dict) -> None:
        for dl in entry.get("requested_downloads") or []:
            path = dl.get("filepath")
            if path and os.path.exists(path):
                files.append(path)
        for sub in entry.get("entries") or []:
            walk(sub)

    walk(info)
    if not files:
        files = [
            os.path.join(workdir, name)
            for name in sorted(os.listdir(workdir))
            if os.path.isfile(os.path.join(workdir, name))
        ]
    return files


def is_video(path: str) -> bool:
    return os.path.splitext(path)[1].lower() in {
        ".mp4", ".mov", ".webm", ".mkv", ".m4v", ".avi", ".gif",
    }


def ffmpeg_audio(path: str, workdir: str) -> str | None:
    """Extract 16 kHz mono wav for whisper; None when ffmpeg is missing."""
    if not shutil.which("ffmpeg"):
        return None
    wav = os.path.join(workdir, "audio.wav")
    try:
        subprocess.run(
            ["ffmpeg", "-y", "-loglevel", "error", "-i", path,
             "-vn", "-ac", "1", "-ar", "16000", wav],
            check=True,
        )
    except subprocess.CalledProcessError:
        return None
    return wav if os.path.exists(wav) else None


def transcribe(wav: str) -> str:
    """Local transcription; the model is tiny/base by default (CPU int8)."""
    from faster_whisper import WhisperModel  # lazy: heavy

    model = WhisperModel(whisper_model(), device="cpu", compute_type="int8")
    segments, _info = model.transcribe(wav, vad_filter=True, beam_size=1)
    return _clean(" ".join(segment.text for segment in segments))


def video_keyframes(path: str, workdir: str, count: int = 8) -> list[str]:
    if not shutil.which("ffmpeg"):
        return []
    frames_dir = os.path.join(workdir, "frames")
    os.makedirs(frames_dir, exist_ok=True)
    try:
        duration = float(
            subprocess.run(
                ["ffprobe", "-v", "error", "-show_entries", "format=duration",
                 "-of", "default=noprint_wrappers=1:nokey=1", path],
                check=True, capture_output=True, text=True,
            ).stdout.strip() or 0
        )
    except Exception:
        duration = 0.0
    fps = f"1/{max(1, int(duration // count))}" if duration > count else "1"
    try:
        subprocess.run(
            ["ffmpeg", "-y", "-loglevel", "error", "-i", path,
             "-vf", f"fps={fps}", "-frames:v", str(count),
             os.path.join(frames_dir, "frame-%02d.jpg")],
            check=True,
        )
    except subprocess.CalledProcessError:
        return []
    return sorted(
        os.path.join(frames_dir, name) for name in os.listdir(frames_dir)
        if name.endswith(".jpg")
    )


_ocr_engine = None


def ocr(path: str) -> str:
    """Read text from an image: rapidocr when installed, tesseract if present."""
    global _ocr_engine
    if _ocr_engine is None:
        try:
            from rapidocr_onnxruntime import RapidOCR  # lazy
            _ocr_engine = ("rapidocr", RapidOCR())
        except Exception:
            _ocr_engine = ("tesseract", None)
    kind, engine = _ocr_engine
    if kind == "rapidocr":
        result, _elapse = engine(path)
        if not result:
            return ""
        return _clean(" ".join(line[1] for line in result))
    if shutil.which("tesseract"):
        try:
            import pytesseract  # lazy
            from PIL import Image
            return _clean(pytesseract.image_to_string(Image.open(path)))
        except Exception:
            return ""
    return ""


def extract(url: str) -> dict:
    workdir = tempfile.mkdtemp(prefix="reel-", dir=os.path.join(data_dir(), "tmp")
                              if os.path.isdir(os.path.join(data_dir(), "tmp")) else None)
    try:
        info = download(url, workdir)
        entries = info.get("entries") or [info]
        files = downloaded_files(info, workdir)
        media_type = "post"
        if any(is_video(path) for path in files):
            media_type = "reel"
        if len(entries) > 1:
            media_type = "carousel"

        caption = _clean(info.get("description") or info.get("title"))
        author = _clean(
            info.get("uploader") or info.get("channel") or info.get("uploader_id")
        )
        transcript_parts: list[str] = []
        ocr_parts: list[str] = []
        for path in files:
            if is_video(path):
                wav = ffmpeg_audio(path, workdir)
                if wav:
                    try:
                        transcript_parts.append(transcribe(wav))
                    except Exception as exc:  # never lose the download over ASR
                        print(f"transcribe skipped: {exc}", file=sys.stderr)
                ocr_parts.extend(ocr(frame) for frame in video_keyframes(path, workdir))
            else:
                ocr_parts.append(ocr(path))
        return {
            "url": _clean(info.get("webpage_url") or url),
            "author": author,
            "caption": caption,
            "transcript": _clean(" ".join(p for p in transcript_parts if p)),
            "ocr_text": _clean(" ".join(p for p in ocr_parts if p)),
            "media_type": media_type,
            "extracted_at": _dt.datetime.now(_dt.timezone.utc).isoformat(timespec="seconds"),
        }
    finally:
        shutil.rmtree(workdir, ignore_errors=True)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Extract one social media link.")
    parser.add_argument("--url", required=True, help="the link from Telegram")
    parser.add_argument("--out", required=True, help="where the JSON goes")
    args = parser.parse_args(argv)
    if not URL_RE.match(args.url):
        print(f"not a URL: {args.url}", file=sys.stderr)
        return 2
    try:
        result = extract(args.url)
    except LoginWall as exc:
        print(f"login wall: {exc}", file=sys.stderr)
        return 3
    except Exception as exc:  # the daemon reports the message, it never crashes
        print(f"extract failed: {exc}", file=sys.stderr)
        return 1
    os.makedirs(os.path.dirname(os.path.abspath(args.out)), exist_ok=True)
    with open(args.out, "w", encoding="utf-8") as handle:
        json.dump(result, handle, ensure_ascii=False)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())