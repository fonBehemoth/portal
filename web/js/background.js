// Background processing on the participant's own device (video is processed BEFORE it leaves the device).
// Main method: MODNet portrait matting (Apache-2.0) through onnxruntime-web (MIT), on the graphics card (WebGPU)
// when available, otherwise on the processor (WebAssembly).
// Modes: 'blur' = background smeared beyond recognition, 'hide' = plain background. The person stays sharp.
// Implements LiveKit's TrackProcessor interface (name, processedTrack, init, restart, destroy).

const MODEL_URL = new URL('../vendor/modnet/modnet.onnx', import.meta.url).href;
const ORT_URL = new URL('../vendor/ort/ort.webgpu.bundle.min.mjs', import.meta.url).href;
const ORT_DIR = new URL('../vendor/ort/', import.meta.url).href;
const PLAIN = '#3F5469';

let sessionPromise = null; // the model is loaded once per page
let gpuAllowed = 'gpu' in navigator;

async function loadSession() {
  if (!sessionPromise) {
    sessionPromise = (async () => {
      const ort = await import(ORT_URL);
      ort.env.wasm.wasmPaths = ORT_DIR;
      ort.env.wasm.numThreads = 1; // threads need special server headers; not worth it for the trial
      const providers = gpuAllowed ? ['webgpu', 'wasm'] : ['wasm'];
      const session = await ort.InferenceSession.create(MODEL_URL, { executionProviders: providers, graphOptimizationLevel: 'all' });
      return { ort, session };
    })();
    sessionPromise.catch(() => { sessionPromise = null; });
  }
  return sessionPromise;
}

export function supportsPortalBackground() {
  return typeof OffscreenCanvas !== 'undefined' || !!document.createElement('canvas').captureStream;
}

export class PortalBackground {
  constructor(mode = 'blur') {
    this.name = 'portal-background';
    this.mode = mode;
    this.processedTrack = undefined;
  }

  setMode(mode) { this.mode = mode; }

  async init(opts) {
    const { ort, session } = await loadSession();
    this.ort = ort; this.session = session;
    this.inputName = session.inputNames[0];
    this.source = opts.track;
    this.video = document.createElement('video');
    this.video.muted = true; this.video.playsInline = true;
    this.video.srcObject = new MediaStream([this.source]);
    await this.video.play();
    const s = this.source.getSettings();
    this.w = s.width || this.video.videoWidth || 640;
    this.h = s.height || this.video.videoHeight || 480;

    this.out = document.createElement('canvas'); this.out.width = this.w; this.out.height = this.h;
    this.outCtx = this.out.getContext('2d');
    this.person = document.createElement('canvas'); this.person.width = this.w; this.person.height = this.h;
    this.personCtx = this.person.getContext('2d');
    // model input: short side 256, both sides divisible by 32
    const scale = 256 / Math.min(this.w, this.h);
    this.mw = Math.max(32, Math.round(this.w * scale / 32) * 32);
    this.mh = Math.max(32, Math.round(this.h * scale / 32) * 32);
    this.small = document.createElement('canvas'); this.small.width = this.mw; this.small.height = this.mh;
    this.smallCtx = this.small.getContext('2d', { willReadFrequently: true });
    this.mask = document.createElement('canvas'); this.mask.width = this.mw; this.mask.height = this.mh;
    this.maskCtx = this.mask.getContext('2d');
    this.maskData = this.maskCtx.createImageData(this.mw, this.mh);
    this.prev = null;
    // very strong blur = shrink the background to a few dozen pixels, then stretch it back
    this.tiny = document.createElement('canvas'); this.tiny.width = Math.max(8, Math.round(this.w / 40)); this.tiny.height = Math.max(6, Math.round(this.h / 40));
    this.tinyCtx = this.tiny.getContext('2d');

    const fps = s.frameRate || 30;
    this.processedTrack = this.out.captureStream(fps).getVideoTracks()[0];
    this.running = true; this.busy = false; this.hasMask = false;
    this.timer = setInterval(() => this.frame(), 1000 / fps); // setInterval keeps working when the tab is in the background
  }

  async restart(opts) { this.destroy(); await this.init(opts); }

  async destroy() { // async: LiveKit calls destroy().catch(...)
    this.running = false;
    clearInterval(this.timer);
    this.processedTrack?.stop();
    if (this.video) { this.video.pause(); this.video.srcObject = null; }
  }

  frame() {
    if (!this.running || this.video.readyState < 2) return;
    if (!this.busy) { this.busy = true; this.segment().catch((e) => { if (!this.warned) { this.warned = true; console.warn('MODNet segment error', e); } }).finally(() => { this.busy = false; }); }
    const { outCtx: o, w, h } = this;
    // background
    if (this.mode === 'hide') { o.fillStyle = PLAIN; o.fillRect(0, 0, w, h); }
    else {
      this.tinyCtx.imageSmoothingEnabled = true;
      this.tinyCtx.drawImage(this.video, 0, 0, this.tiny.width, this.tiny.height);
      o.imageSmoothingEnabled = true; o.imageSmoothingQuality = 'high';
      o.drawImage(this.tiny, 0, 0, w, h);
    }
    if (!this.hasMask) return; // until the first mask is ready, show only the background (never the room)
    // person = camera frame cut out by the mask
    const p = this.personCtx;
    p.globalCompositeOperation = 'copy';
    p.drawImage(this.video, 0, 0, w, h);
    p.globalCompositeOperation = 'destination-in';
    p.imageSmoothingEnabled = true; p.imageSmoothingQuality = 'high';
    p.drawImage(this.mask, 0, 0, w, h);
    o.drawImage(this.person, 0, 0);
  }

  async segment() {
    const { mw, mh } = this;
    this.smallCtx.drawImage(this.video, 0, 0, mw, mh);
    const px = this.smallCtx.getImageData(0, 0, mw, mh).data;
    const n = mw * mh, input = new Float32Array(3 * n);
    for (let i = 0; i < n; i++) { // RGB, normalised to -1..1, channels first
      input[i] = px[i * 4] / 127.5 - 1; input[n + i] = px[i * 4 + 1] / 127.5 - 1; input[2 * n + i] = px[i * 4 + 2] / 127.5 - 1;
    }
    const tensor = new this.ort.Tensor('float32', input, [1, 3, mh, mw]);
    const t0 = performance.now();
    let result;
    if (!this.logged && gpuAllowed) {
      // some graphics cards (or software emulation) are slower than the processor: if the first run hangs, switch to the processor
      const slow = new Promise(r => setTimeout(() => r('slow'), 4000));
      result = await Promise.race([this.session.run({ [this.inputName]: tensor }), slow]);
      if (result === 'slow') {
        console.warn('MODNet: graphics card too slow, switching to processor');
        gpuAllowed = false; sessionPromise = null;
        const { session } = await loadSession();
        this.session = session;
        result = await this.session.run({ [this.inputName]: tensor });
      }
    } else {
      result = await this.session.run({ [this.inputName]: tensor });
    }
    this.lastMs = performance.now() - t0;
    if (!this.logged) { this.logged = true; console.info('MODNet first run ms', Math.round(this.lastMs), mw + 'x' + mh); }
    const matte = result[this.session.outputNames[0]].data;
    // smooth between frames so edges do not flicker
    if (!this.prev) this.prev = new Float32Array(matte);
    const d = this.maskData.data, prev = this.prev;
    for (let i = 0; i < n; i++) {
      const a = prev[i] = prev[i] * 0.35 + matte[i] * 0.65;
      d[i * 4] = d[i * 4 + 1] = d[i * 4 + 2] = 255;
      d[i * 4 + 3] = a < 0.08 ? 0 : a > 0.92 ? 255 : a * 255; // clean almost-certain areas, keep soft hair edges
    }
    this.maskCtx.putImageData(this.maskData, 0, 0);
    this.hasMask = true;
  }
}
