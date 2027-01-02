// Live translation: cuts the user's OWN microphone into phrases and sends them to the server.
// Subtitles come back through the chat connection (event "caption"), in every listener's language.
import * as api from './api.js';

const RATE = 16000;
const MIN_MS = 1500, MAX_MS = 8000, PAUSE_MS = 600;
const SILENCE = 0.012; // loudness below this counts as a pause

export class LiveSender {
  constructor(chatId) { this.chatId = chatId; this.ctx = null; }

  async start(mediaStreamTrack) {
    this.stop();
    this.ctx = new AudioContext({ sampleRate: RATE }); // the browser resamples to 16 kHz
    await this.ctx.audioWorklet.addModule(new URL('./pcm-worklet.js', import.meta.url));
    const src = this.ctx.createMediaStreamSource(new MediaStream([mediaStreamTrack]));
    const tap = new AudioWorkletNode(this.ctx, 'pcm-tap');
    this.buf = []; this.len = 0; this.voiced = 0; this.quiet = 0;
    tap.port.onmessage = (e) => this.feed(e.data);
    src.connect(tap); // not connected to speakers: nothing is heard
  }

  feed(block) {
    let sum = 0;
    for (const v of block) sum += v * v;
    const loud = Math.sqrt(sum / block.length) > SILENCE;
    const ms = block.length * 1000 / RATE;
    if (!loud && !this.voiced) { this.buf = [block]; this.len = block.length; return; } // keep a short lead-in only
    this.buf.push(block); this.len += block.length;
    if (loud) { this.voiced += ms; this.quiet = 0; } else this.quiet += ms;
    const total = this.len * 1000 / RATE;
    if ((this.quiet >= PAUSE_MS && total >= MIN_MS) || total >= MAX_MS) this.flush();
  }

  flush() {
    const enough = this.voiced >= 300;
    const pcm = new Int16Array(this.len);
    let o = 0;
    for (const b of this.buf) for (const v of b) pcm[o++] = Math.max(-1, Math.min(1, v)) * 0x7fff;
    this.buf = []; this.len = 0; this.voiced = 0; this.quiet = 0;
    if (enough) api.liveAudio(this.chatId, pcm.buffer).catch(() => { /* service busy or off: this phrase is dropped */ });
  }

  stop() { this.ctx?.close(); this.ctx = null; }
}
