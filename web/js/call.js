// Calls on LiveKit: 1-to-1 and group, camera, microphone, background blur, recording.
import { Room, RoomEvent, Track, BackgroundProcessor, supportsBackgroundProcessors } from '../vendor/livekit.bundle.mjs';
import * as api from './api.js';
import { t } from './i18n.js';
import { CallRecorder } from './recorder.js';
import { LiveSender } from './live.js';
import { PortalBackground, supportsPortalBackground } from './background.js';

const ASSETS = {
  tasksVisionFileSet: new URL('../vendor/mediapipe/wasm', import.meta.url).href,
  // multiclass model (hair, body, face, clothes separately) outlines a person better than the small selfie model
  modelAssetPath: new URL('../vendor/mediapipe/selfie_multiclass_256x256.tflite', import.meta.url).href,
};
const PLAIN_BG = new URL('../vendor/mediapipe/background-plain.png', import.meta.url).href;
const MAX_BLUR = 64; // the library's strongest blur

export class Call {
  constructor(chatId, el, onEnd) {
    this.chatId = chatId; this.el = el; this.onEnd = onEnd;
    this.room = null; this.blur = null; this.recorder = new CallRecorder();
    this.live = false; this.sender = new LiveSender(chatId);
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
    const st = await api.liveState(this.chatId).catch(() => null);
    if (st?.on) await this.liveChanged(true);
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
    if (track.kind === Track.Kind.Audio) this.recorder.addTrack(track.sid || p.identity, p.identity, track.mediaStreamTrack);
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

  // mode: 'blur' (background smeared beyond recognition) or 'hide' (plain background). Pressing again turns it off.
  // Main: MODNet (best edges); fallback: MediaPipe if MODNet cannot start on this device.
  async setBackground(mode) {
    const pub = this.room.localParticipant.getTrackPublication(Track.Source.Camera);
    if (!pub?.track) return;
    const next = this.bgMode === mode ? 'off' : mode;
    if (next === 'off') {
      await pub.track.stopProcessor(); this.blur = null;
    } else if (this.blur instanceof PortalBackground) {
      this.blur.setMode(next);
    } else if (this.blur) {
      await this.blur.switchTo(next === 'blur' ? { mode: 'background-blur', blurRadius: MAX_BLUR } : { mode: 'virtual-background', imagePath: PLAIN_BG });
    } else {
      try {
        if (!supportsPortalBackground()) throw new Error('unsupported');
        this.blur = new PortalBackground(next);
        await pub.track.setProcessor(this.blur);
      } catch (e) {
        console.warn('MODNet background failed, using MediaPipe', e);
        this.blur = null;
        if (!supportsBackgroundProcessors()) { alertBox(t('blur_unsupported')); return; }
        const opts = next === 'blur' ? { mode: 'background-blur', blurRadius: MAX_BLUR } : { mode: 'virtual-background', imagePath: PLAIN_BG };
        this.blur = BackgroundProcessor({ ...opts, assetPaths: ASSETS, temporalSmoothing: true, alphaRange: [0.25, 0.75] });
        await pub.track.setProcessor(this.blur);
      }
    }
    this.bgMode = next;
    this.refreshButtons();
  }
  toggleBlur() { return this.setBackground('blur'); }

  async toggleRecording() {
    if (!this.recorder.active) {
      await api.recordingNotice(this.chatId, 'started'); // everyone is told first, then recording begins
      this.recorder.start();
      const lp = this.room.localParticipant;
      lp.audioTrackPublications.forEach(pub => pub.track && this.recorder.addTrack(pub.trackSid, lp.identity, pub.track.mediaStreamTrack));
      this.room.remoteParticipants.forEach(p => p.audioTrackPublications.forEach(pub => pub.track && this.recorder.addTrack(pub.trackSid, p.identity, pub.track.mediaStreamTrack)));
    } else {
      const parts = await this.recorder.stop();
      await api.recordingNotice(this.chatId, 'stopped');
      if (parts.length) {
        const tracks = [];
        for (const p of parts) {
          const { fileId } = await api.upload(this.chatId, p.file, 'recording');
          tracks.push({ fileId, userId: p.userId, offsetMs: p.offsetMs });
        }
        // language is detected from each person's speech, not taken from the interface
        await api.transcribeCall(this.chatId, tracks, 'auto');
      }
    }
    this.refreshButtons();
  }

  // Live translation. Anyone in the call turns it on or off for everybody (everyone sees a banner).
  toggleLive() { return api.setLive(this.chatId, !this.live); }

  async liveChanged(on) {
    this.live = on;
    if (on) {
      const pub = this.room?.localParticipant.getTrackPublication(Track.Source.Microphone);
      if (pub?.track) await this.sender.start(pub.track.mediaStreamTrack).catch(e => console.warn('live audio', e));
    } else this.sender.stop();
    this.el.querySelector('.captions').hidden = !on;
    this.refreshButtons();
  }

  showCaption(c, lang, name) {
    const box = this.el.querySelector('.captions');
    const li = document.createElement('li');
    const who = document.createElement('b'); who.textContent = name + ': ';
    li.append(who, document.createTextNode((c.translations && c.translations[lang]) || c.text));
    box.append(li);
    while (box.children.length > 3) box.firstElementChild.remove();
  }

  refreshButtons() {
    const lp = this.room?.localParticipant; if (!lp) return;
    const set = (sel, key) => { const b = this.el.querySelector(sel); b.dataset.i18n = key; b.textContent = t(key); };
    set('.mic', lp.isMicrophoneEnabled ? 'mic_off' : 'mic_on');
    set('.cam', lp.isCameraEnabled ? 'cam_off' : 'cam_on');
    set('.blur', this.bgMode === 'blur' ? 'blur_off' : 'blur_on');
    set('.live', this.live ? 'live_off' : 'live_on');
    set('.rec', this.recorder.active ? 'record_stop' : 'record_start');
  }

  async leave() {
    if (this.recorder.active) await this.toggleRecording();
    this.sender.stop();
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
