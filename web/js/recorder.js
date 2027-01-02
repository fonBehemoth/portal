// Records the call in the browser: each participant's voice into a SEPARATE file,
// so the transcript shows exactly who said what.
// Technical trial only: the rules for recording are not approved yet.
const TYPES = ['audio/webm;codecs=opus', 'audio/mp4', 'audio/webm'];

export class CallRecorder {
  constructor() { this.parts = new Map(); this.done = []; this.t0 = 0; this.on = false; }

  get active() { return this.on; }

  start() { this.on = true; this.t0 = performance.now(); this.done = []; }

  // id: unique per track; identity: LiveKit identity "u<userId>"
  addTrack(id, identity, mediaStreamTrack) {
    if (!this.on || this.parts.has(id)) return;
    const userId = parseInt(String(identity).replace(/^u/, ''), 10);
    if (!userId) return;
    const mimeType = TYPES.find(t => window.MediaRecorder && MediaRecorder.isTypeSupported(t)) || '';
    const rec = new MediaRecorder(new MediaStream([mediaStreamTrack]), mimeType ? { mimeType } : undefined);
    const part = { rec, userId, offsetMs: Math.round(performance.now() - this.t0), chunks: [] };
    rec.ondataavailable = e => { if (e.data.size) part.chunks.push(e.data); };
    rec.start(1000);
    this.parts.set(id, part);
  }

  removeTrack(id) { // person left or muted their track: keep what was recorded
    const part = this.parts.get(id);
    if (!part) return;
    this.parts.delete(id);
    this.done.push(this.finish(part));
  }

  finish(part) {
    return new Promise(resolve => {
      part.rec.onstop = () => {
        const type = part.rec.mimeType || 'audio/webm';
        const ext = type.includes('mp4') ? 'm4a' : 'webm';
        resolve({ userId: part.userId, offsetMs: part.offsetMs, file: new File(part.chunks, `voice-u${part.userId}-${part.offsetMs}.${ext}`, { type }) });
      };
      if (part.rec.state !== 'inactive') part.rec.stop(); else part.rec.onstop();
    });
  }

  // returns [{userId, offsetMs, file}]
  async stop() {
    this.on = false;
    for (const [id, part] of this.parts) { this.parts.delete(id); this.done.push(this.finish(part)); }
    const all = await Promise.all(this.done);
    this.done = [];
    return all.filter(p => p.file.size > 0);
  }
}
