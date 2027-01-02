"""Verbatim transcript of one audio/video file with faster-whisper (MIT).

Usage: python transcribe.py <file> <language: en|de|uk|ru|auto> [--segments]
Prints the text to stdout; with --segments prints JSON [{"start": s, "end": s, "text": "..."}]. The model runs locally on the company server.

Audio is unpacked by a SEPARATE ffmpeg program (LGPL build, replaceable file),
not by a library inside this program. Any format ffmpeg reads works
(call recordings, mp3 from a voice recorder, video).

Settings (environment):
  PORTAL_FFMPEG         path to ffmpeg(.exe); default: ffmpeg\bin in the portal folder, then PATH
  PORTAL_WHISPER_MODEL  model name or folder, default "small"
  PORTAL_WHISPER_DIR    folder with downloaded models
  PORTAL_WHISPER_DEVICE auto | cpu | cuda
"""
import json
import os
import subprocess
import sys

import types

import numpy as np

# faster-whisper imports PyAV at start but uses it only to unpack files, which we do with
# the separate ffmpeg program. A placeholder lets it start without PyAV (and its bundled FFmpeg).
sys.modules.setdefault("av", types.ModuleType("av"))
from faster_whisper import WhisperModel  # noqa: E402

SAMPLE_RATE = 16000  # what Whisper works with anyway


def find_ffmpeg() -> str:
    """PORTAL_FFMPEG, else ffmpeg/bin/ffmpeg(.exe) in the portal folder, else ffmpeg from PATH."""
    if os.environ.get("PORTAL_FFMPEG"):
        return os.environ["PORTAL_FFMPEG"]
    here = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
    for name in ("ffmpeg.exe", "ffmpeg"):
        p = os.path.join(here, "ffmpeg", "bin", name)
        if os.path.isfile(p):
            return p
    return "ffmpeg"


def load_audio(path: str) -> np.ndarray:
    """Unpack any file into 16 kHz mono with the external ffmpeg program."""
    cmd = [find_ffmpeg(), "-nostdin", "-loglevel", "error",
           "-i", path, "-vn", "-ac", "1", "-ar", str(SAMPLE_RATE), "-f", "s16le", "-"]
    pcm = subprocess.run(cmd, capture_output=True, check=True).stdout
    return np.frombuffer(pcm, np.int16).astype(np.float32) / 32768.0


def main() -> int:
    args = [a for a in sys.argv[1:] if a != "--segments"]
    want_segments = "--segments" in sys.argv[1:]
    if len(args) != 2:
        print(__doc__, file=sys.stderr)
        return 2
    path, lang = args
    if lang not in {"en", "de", "uk", "ru"}:
        lang = None  # let the model detect it
    audio = load_audio(path)
    model = WhisperModel(
        os.environ.get("PORTAL_WHISPER_MODEL", "small"),
        device=os.environ.get("PORTAL_WHISPER_DEVICE", "auto"),
        compute_type="int8",
        download_root=os.environ.get("PORTAL_WHISPER_DIR") or None,
    )
    segments, _ = model.transcribe(audio, language=lang, vad_filter=True)
    if want_segments:
        out = [{"start": round(s.start, 2), "end": round(s.end, 2), "text": s.text.strip()} for s in segments]
        sys.stdout.write(json.dumps(out, ensure_ascii=False))
    else:
        print(" ".join(s.text.strip() for s in segments))
    return 0


if __name__ == "__main__":
    sys.exit(main())
