// Calls on LiveKit: 1-to-1 and group, camera, microphone, background blur, recording.
import { Room, RoomEvent, Track, BackgroundProcessor, supportsBackgroundProcessors } from '../vendor/livekit.bundle.mjs';
import * as api from './api.js';
import { t } from './i18n.js';
import { CallRecorder } from './recorder.js';

const ASSETS = {
  tasksVisionFileSet: new URL('../vendor/mediapipe/wasm', import.meta.url).href,
  modelAssetPath: new URL('../vendor/mediapipe/selfie_segmenter.tflite', import.meta.url).href,
};
const PLAIN_BG = new URL('../vendor/mediapipe/background-plain.png', import.meta.url).href;
const MAX_BLUR = 64; // the library's strongest blur

export class Call {
  constructor(chatId, el, onEnd) {
    this.chatId = chatId; this.el = el; this.onEnd = onEnd;
    this.room = null; this.blur = null; this.recorder = new CallRecorder();
  }

  async join() {
    if (!window.isSecureContext) { alertBox(t('need_https')); return; }
    const { token, url } = await api.callToken(this.chatId);
    this.room = new Room({ adaptiveStream: true, dynacast: true });
    const r = this.room;
    r.on(RoomEvent.TrackSubscribed, (track, pub, p) => this.attach(track, p))
     .on(RoomEvent.TrackUnsubscribed, (track, pub, p) => this.detach(track, p))
     .on(RoomEvent.LocalTrackPublished, (pub) => this.attach(pub.track, r.localParticipant))
     .on(RoomEvent.LocalTrackUnpublished, (pub) => this.detach(pub.track, r.localParticipant))
     .on(RoomEvent.ParticipantConnected, () => this.updateCount())
     .on(RoomEvent.ParticipantDisconnected, (p) => { this.el.querySelector(`[data-p="${CSS.escape(p.identity)}"]`)?.remove(); this.updateCount(); })
     .on(RoomEvent.Disconnected, () => this.cleanup());
    await r.connect(url, token);
    await r.localParticipant.enableCameraAndMicrophone().catch(() => r.localParticipant.setMicrophoneEnabled(true));
    this.updateCount();
    this.refreshButtons();
  }

  tile(p) {
    let tile = this.el.querySelector(`[data-p="${CSS.escape(p.identity)}"]`);
    if (!tile) {
      tile = document.createElement('div');
      tile.className = 'tile'; tile.dataset.p = p.identity;
      const name = document.createElement('span');
      name.className = 'name'; name.textContent = p === this.room.localParticipant ? t('you') : (p.name || p.identity);
      tile.append(name);
      this.el.querySelector('.tiles').append(tile);
    }
    return tile;
  }

  attach(track, p) {
    if (!track) return;
    const tile = this.tile(p);
    const media = track.attach();
    if (p === this.room.localParticipant && track.kind === Track.Kind.Audio) media.muted = true; // no echo of own voice
    if (track.kind === Track.Kind.Audio) media.hidden = true;
    tile.prepend(media);
    if (track.kind === Track.Kind.Audio) this.recorder.addTrack(track.sid || p.identity, track.mediaStreamTrack);
  }

  detach(track, p) {
    if (!track) return;
    track.detach().forEach(e => e.remove());
    if (track.kind === Track.Kind.Audio) this.recorder.removeTrack(track.sid || p.identity);
  }

  updateCount() {
    const n = this.room ? this.room.remoteParticipants.size + 1 : 0;
    this.el.querySelector('.count').textContent = `${t('participants')}: ${n}`;
  }

  async toggleMic() { const lp = this.room.localParticipant; await lp.setMicrophoneEnabled(!lp.isMicrophoneEnabled); this.refreshButtons(); }
  async toggleCam() { const lp = this.room.localParticipant; await lp.setCameraEnabled(!lp.isCameraEnabled); this.blur = null; this.bgMode = 'off'; this.refreshButtons(); }

  // mode: 'blur' (strong blur) or 'hide' (background fully replaced by a plain picture)
  async setBackground(mode) {
    if (!supportsBackgroundProcessors()) { alertBox(t('blur_unsupported')); return; }
    const pub = this.room.localParticipant.getTrackPublication(Track.Source.Camera);
    if (!pub?.track) return;
    const next = this.bgMode === mode ? 'off' : mode;
    const opts = next === 'blur' ? { mode: 'background-blur', blurRadius: MAX_BLUR }
      : next === 'hide' ? { mode: 'virtual-background', imagePath: PLAIN_BG } : { mode: 'disabled' };
    if (!this.blur) { this.blur = BackgroundProcessor({ ...opts, assetPaths: ASSETS }); await pub.track.setProcessor(this.blur); }
    else await this.blur.switchTo(opts);
    this.bgMode = next;
    this.refreshButtons();
  }
  toggleBlur() { return this.setBackground('blur'); }
  toggleHideBackground() { return this.setBackground('hide'); }

  async toggleRecording() {
    if (!this.recorder.active) {
      await api.recordingNotice(this.chatId, 'started'); // everyone is told first, then recording begins
      this.recorder.start();
      const lp = this.room.localParticipant;
      lp.audioTrackPublications.forEach(pub => pub.track && this.recorder.addTrack(pub.trackSid, pub.track.mediaStreamTrack));
      this.room.remoteParticipants.forEach(p => p.audioTrackPublications.forEach(pub => pub.track && this.recorder.addTrack(pub.trackSid, pub.track.mediaStreamTrack)));
    } else {
      const file = await this.recorder.stop();
      await api.recordingNotice(this.chatId, 'stopped');
      if (file && file.size) {
        const { fileId } = await api.upload(this.chatId, file, 'recording');
        await api.transcribe(this.chatId, fileId, 'auto'); // speakers' language is detected from the sound, not taken from the interface
      }
    }
    this.refreshButtons();
  }

  refreshButtons() {
    const lp = this.room?.localParticipant; if (!lp) return;
    const set = (sel, key) => { const b = this.el.querySelector(sel); b.dataset.i18n = key; b.textContent = t(key); };
    set('.mic', lp.isMicrophoneEnabled ? 'mic_off' : 'mic_on');
    set('.cam', lp.isCameraEnabled ? 'cam_off' : 'cam_on');
    set('.blur', this.bgMode === 'blur' ? 'blur_off' : 'blur_on');
    set('.hidebg', this.bgMode === 'hide' ? 'hide_bg_off' : 'hide_bg_on');
    set('.rec', this.recorder.active ? 'record_stop' : 'record_start');
  }

  async leave() {
    if (this.recorder.active) await this.toggleRecording();
    await this.room?.disconnect();
    this.cleanup();
  }

  cleanup() {
    this.el.querySelector('.tiles').replaceChildren();
    this.room = null; this.onEnd?.();
  }
}

function alertBox(text) {
  const box = document.getElementById('toast');
  box.textContent = text; box.hidden = false;
  setTimeout(() => { box.hidden = true; }, 5000);
}
export { alertBox };
