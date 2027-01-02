"""Speech service for live translation: keeps the models in memory (loading them takes long).

Runs only on the same machine as the portal server (listens on 127.0.0.1) and needs a secret
token that the portal passes in the X-Portal-Token header.

  POST /transcribe?lang=auto   body: raw PCM, 16 kHz, mono, signed 16-bit little endian
       -> {"lang": "ru", "text": "..."}
  POST /translate              body: {"text": "...", "source": "ru", "targets": ["de", "en"]}
       -> {"de": "...", "en": "..."}
  GET  /health                 -> {"ok": true}

Models (both local, no internet):
  speech:      faster-whisper (MIT), PORTAL_WHISPER_MODEL / PORTAL_WHISPER_DIR
  translation: MADLAD-400 3B in CTranslate2 format (Apache-2.0), PORTAL_MT_DIR
Start: python speechd.py   (port PORTAL_SPEECHD_PORT, default 8791; token PORTAL_SPEECHD_TOKEN)
"""
import json
import re
import os
import sys
import threading
import types
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlparse

import numpy as np

sys.modules.setdefault("av", types.ModuleType("av"))  # see transcribe.py: PyAV is not used
import ctranslate2  # noqa: E402
import sentencepiece  # noqa: E402
from faster_whisper import WhisperModel  # noqa: E402

LANGS = {"en", "de", "uk", "ru"}
SENTENCE = re.compile(r"(?<=[.!?…])\s+")
MAX_BODY = 16000 * 2 * 30  # at most 30 seconds of audio per request
TOKEN = os.environ.get("PORTAL_SPEECHD_TOKEN", "")
DEVICE = os.environ.get("PORTAL_WHISPER_DEVICE", "auto")

whisper = WhisperModel(os.environ.get("PORTAL_WHISPER_MODEL", "small"), device=DEVICE, compute_type="int8",
                       download_root=os.environ.get("PORTAL_WHISPER_DIR") or None)
mt_dir = os.environ.get("PORTAL_MT_DIR", "")
mt = ctranslate2.Translator(mt_dir, device="cuda" if DEVICE == "cuda" else "cpu", compute_type="int8") if mt_dir else None
sp = sentencepiece.SentencePieceProcessor(model_file=os.path.join(mt_dir, "sentencepiece.model")) if mt_dir else None
speech_lock, mt_lock = threading.Lock(), threading.Lock()


def transcribe(pcm: bytes, lang: str) -> dict:
    audio = np.frombuffer(pcm, np.int16).astype(np.float32) / 32768.0
    with speech_lock:
        segments, info = whisper.transcribe(audio, language=lang if lang in LANGS else None, vad_filter=True,
                                            condition_on_previous_text=False)
        text = " ".join(s.text.strip() for s in segments).strip()
    return {"lang": info.language, "text": text}


def translate(text: str, source: str, targets: list) -> dict:
    out = {}
    todo = [t for t in targets if t in LANGS and t != source]
    for t in targets:
        if t == source:
            out[t] = text
    if not todo or not text:
        return out
    if mt is None:
        raise RuntimeError("translation model not configured (PORTAL_MT_DIR)")
    # MADLAD tends to "continue" after the translation (invents extra sentences).
    # So: translate sentence by sentence and keep only the first sentence of each answer.
    sents = [x for x in SENTENCE.split(text.strip()) if x]
    batch, index = [], []
    for t in todo:
        for x in sents:
            batch.append(sp.encode(f"<2{t}> " + x, out_type=str))
            index.append(t)
    with mt_lock:
        res = mt.translate_batch(batch, beam_size=2, max_decoding_length=200)
    parts = {t: [] for t in todo}
    for t, r in zip(index, res):
        y = SENTENCE.split(sp.decode(r.hypotheses[0]).strip())
        parts[t].append(y[0] if y else "")
    for t in todo:
        out[t] = " ".join(p for p in parts[t] if p)
    return out


class Handler(BaseHTTPRequestHandler):
    def _send(self, code: int, obj: dict):
        body = json.dumps(obj, ensure_ascii=False).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def _authorized(self) -> bool:
        return bool(TOKEN) and self.headers.get("X-Portal-Token", "") == TOKEN

    def do_GET(self):
        if urlparse(self.path).path == "/health":
            return self._send(200, {"ok": True, "translation": mt is not None})
        self._send(404, {"error": "not_found"})

    def do_POST(self):
        if not self._authorized():
            return self._send(401, {"error": "token"})
        n = int(self.headers.get("Content-Length") or 0)
        if n <= 0 or n > MAX_BODY:
            return self._send(413, {"error": "size"})
        body = self.rfile.read(n)
        url = urlparse(self.path)
        try:
            if url.path == "/transcribe":
                lang = parse_qs(url.query).get("lang", ["auto"])[0]
                return self._send(200, transcribe(body, lang))
            if url.path == "/translate":
                req = json.loads(body)
                return self._send(200, translate(str(req.get("text", ""))[:2000], str(req.get("source", "")), list(req.get("targets", []))[:8]))
        except Exception as e:  # never crash the service on one bad request
            return self._send(500, {"error": str(e)[:300]})
        self._send(404, {"error": "not_found"})

    def log_message(self, fmt, *args):
        pass  # no request log: it would contain nothing useful and may leak timing of conversations


def main():
    if not TOKEN:
        print("PORTAL_SPEECHD_TOKEN is required", file=sys.stderr)
        return 2
    port = int(os.environ.get("PORTAL_SPEECHD_PORT", "8791"))
    print(f"speechd ready on 127.0.0.1:{port} (translation: {'on' if mt else 'off'})", flush=True)
    ThreadingHTTPServer(("127.0.0.1", port), Handler).serve_forever()
    return 0


if __name__ == "__main__":
    sys.exit(main())
