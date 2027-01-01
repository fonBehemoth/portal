"""Verbatim transcript of one audio file with faster-whisper (MIT).

Usage: python transcribe.py <audio file> <language: en|de|uk|ru>
Prints the text to stdout. The model runs locally on the company server.
Model size via env PORTAL_WHISPER_MODEL (default "small"); model folder via PORTAL_WHISPER_DIR.
"""
import os
import sys

from faster_whisper import WhisperModel


def main() -> int:
    if len(sys.argv) != 3:
        print(__doc__, file=sys.stderr)
        return 2
    audio, lang = sys.argv[1], sys.argv[2]
    if lang not in {"en", "de", "uk", "ru"}:
        lang = None  # let the model detect it
    model = WhisperModel(
        os.environ.get("PORTAL_WHISPER_MODEL", "small"),
        device=os.environ.get("PORTAL_WHISPER_DEVICE", "auto"),
        compute_type="int8",
        download_root=os.environ.get("PORTAL_WHISPER_DIR") or None,
    )
    segments, _ = model.transcribe(audio, language=lang, vad_filter=True)
    print(" ".join(s.text.strip() for s in segments))
    return 0


if __name__ == "__main__":
    sys.exit(main())
