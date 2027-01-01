// Records the call's sound (everyone's microphones mixed) in the browser.
// Technical trial only: the rules for recording are not approved yet.
export class CallRecorder {
  constructor() { this.ctx = null; this.dest = null; this.sources = new Map(); this.rec = null; this.chunks = []; }

  start() {
    this.ctx = new (window.AudioContext || window.webkitAudioContext)();
    this.dest = this.ctx.createMediaStreamDestination();
    const types = ['audio/webm;codecs=opus', 'audio/mp4', 'audio/webm'];
    const mimeType = types.find(t => window.MediaRecorder && MediaRecorder.isTypeSupported(t)) || '';
    this.rec = new MediaRecorder(this.dest.stream, mimeType ? { mimeType } : undefined);
    this.chunks = [];
    this.rec.ondataavailable = e => { if (e.data.size) this.chunks.push(e.data); };
    this.rec.start(1000);
  }

  // Add or remove an audio track (called when people join or leave).
  addTrack(id, mediaStreamTrack) {
    if (!this.ctx || this.sources.has(id)) return;
    const src = this.ctx.createMediaStreamSource(new MediaStream([mediaStreamTrack]));
    src.connect(this.dest);
    this.sources.set(id, src);
  }
  removeTrack(id) { const s = this.sources.get(id); if (s) { s.disconnect(); this.sources.delete(id); } }

  get active() { return !!this.rec && this.rec.state === 'recording'; }

  stop() {
    return new Promise(resolve => {
      if (!this.rec) return resolve(null);
      this.rec.onstop = () => {
        const type = this.rec.mimeType || 'audio/webm';
        const ext = type.includes('mp4') ? 'm4a' : 'webm';
        const file = new File(this.chunks, `recording-${Date.now()}.${ext}`, { type });
        this.sources.forEach(s => s.disconnect()); this.sources.clear();
        this.ctx.close(); this.rec = null;
        resolve(file);
      };
      this.rec.stop();
    });
  }
}
