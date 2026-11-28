/**
 * v3 — six very soft notification sounds, synthesized with Web Audio
 * (no audio files: zero bytes to download, nothing to cache).
 *
 * Each voice is a tiny envelope-shaped oscillator patch run through a gentle
 * low-pass + master gain, so even at 100% they stay calm. One shared
 * AudioContext is created lazily and unlocked on the first user gesture
 * (browsers block audio before any interaction).
 */
export type SoundId = "drop" | "bubble" | "crystal" | "wood" | "chime" | "pop";
export const SOUND_IDS: SoundId[] = ["drop", "bubble", "crystal", "wood", "chime", "pop"];
export const DEFAULT_SOUND: SoundId = "drop";

let ctx: AudioContext | null = null;

function audio(): AudioContext | null {
  if (typeof window === "undefined") return null;
  if (!ctx) {
    const AC = window.AudioContext ?? (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
    if (!AC) return null;
    try {
      ctx = new AC();
    } catch {
      return null;
    }
  }
  if (ctx.state === "suspended") void ctx.resume().catch(() => {});
  return ctx;
}

if (typeof window !== "undefined") {
  const unlock = () => {
    const c = audio();
    if (c && c.state === "running") {
      window.removeEventListener("pointerdown", unlock);
      window.removeEventListener("keydown", unlock);
    }
  };
  window.addEventListener("pointerdown", unlock, { passive: true });
  window.addEventListener("keydown", unlock);
}

type Out = { c: AudioContext; out: AudioNode; t: number };

/** One enveloped oscillator: attack → exponential decay. */
function tone(o: Out, opts: { type?: OscillatorType; f0: number; f1?: number; sweep?: number; at?: number; attack?: number; decay: number; gain: number; detune?: number }) {
  const { c, out } = o;
  const t = o.t + (opts.at ?? 0);
  const osc = c.createOscillator();
  const g = c.createGain();
  osc.type = opts.type ?? "sine";
  osc.frequency.setValueAtTime(opts.f0, t);
  if (opts.f1) osc.frequency.exponentialRampToValueAtTime(opts.f1, t + (opts.sweep ?? 0.08));
  if (opts.detune) osc.detune.value = opts.detune;
  const a = opts.attack ?? 0.006;
  g.gain.setValueAtTime(0.0001, t);
  g.gain.exponentialRampToValueAtTime(opts.gain, t + a);
  g.gain.exponentialRampToValueAtTime(0.0001, t + a + opts.decay);
  osc.connect(g).connect(out);
  osc.start(t);
  osc.stop(t + a + opts.decay + 0.05);
}

/** Short filtered noise burst (the "air" in a pop / the knock of wood). */
function noise(o: Out, opts: { at?: number; decay: number; gain: number; freq: number; q?: number }) {
  const { c, out } = o;
  const t = o.t + (opts.at ?? 0);
  const len = Math.ceil(c.sampleRate * (opts.decay + 0.02));
  const buf = c.createBuffer(1, len, c.sampleRate);
  const data = buf.getChannelData(0);
  for (let i = 0; i < len; i++) data[i] = Math.random() * 2 - 1;
  const src = c.createBufferSource();
  src.buffer = buf;
  const bp = c.createBiquadFilter();
  bp.type = "bandpass";
  bp.frequency.value = opts.freq;
  bp.Q.value = opts.q ?? 1.2;
  const g = c.createGain();
  g.gain.setValueAtTime(opts.gain, t);
  g.gain.exponentialRampToValueAtTime(0.0001, t + opts.decay);
  src.connect(bp).connect(g).connect(out);
  src.start(t);
  src.stop(t + opts.decay + 0.02);
}

const VOICES: Record<SoundId, (o: Out) => void> = {
  // قطره — a water drop: quick upward glide with a soft body
  drop: (o) => {
    tone(o, { f0: 520, f1: 1380, sweep: 0.07, decay: 0.22, gain: 0.5 });
    tone(o, { f0: 260, f1: 690, sweep: 0.07, decay: 0.16, gain: 0.18 });
  },
  // حباب — two little bubbles rising
  bubble: (o) => {
    tone(o, { f0: 340, f1: 860, sweep: 0.06, decay: 0.11, gain: 0.42 });
    tone(o, { f0: 480, f1: 1180, sweep: 0.06, at: 0.085, decay: 0.13, gain: 0.36 });
  },
  // کریستال — glassy shimmer, long gentle tail
  crystal: (o) => {
    tone(o, { f0: 2093, decay: 1.1, gain: 0.16, attack: 0.004 });
    tone(o, { f0: 3136, decay: 0.8, gain: 0.08, attack: 0.004, detune: 6 });
    tone(o, { f0: 4186, decay: 0.55, gain: 0.05, attack: 0.004, detune: -5 });
    tone(o, { f0: 2637, at: 0.07, decay: 0.9, gain: 0.1, attack: 0.004 });
  },
  // زنگ چوبی — marimba-like wooden knock
  wood: (o) => {
    tone(o, { f0: 784, decay: 0.32, gain: 0.42, attack: 0.003 });
    tone(o, { f0: 784 * 3.9, decay: 0.06, gain: 0.12, attack: 0.002 });
    noise(o, { decay: 0.03, gain: 0.08, freq: 1800, q: 3 });
    tone(o, { f0: 1046, at: 0.12, decay: 0.36, gain: 0.3, attack: 0.003 });
    tone(o, { f0: 1046 * 3.9, at: 0.12, decay: 0.05, gain: 0.08, attack: 0.002 });
  },
  // زنگ نرم — soft two-note chime
  chime: (o) => {
    tone(o, { f0: 659.25, decay: 0.9, gain: 0.22, attack: 0.02 });
    tone(o, { f0: 1318.5, decay: 0.5, gain: 0.05, attack: 0.02 });
    tone(o, { f0: 987.77, at: 0.16, decay: 1.0, gain: 0.2, attack: 0.02 });
    tone(o, { f0: 1975.5, at: 0.16, decay: 0.5, gain: 0.04, attack: 0.02 });
  },
  // پاپ — a soft cork-like pop
  pop: (o) => {
    tone(o, { f0: 900, f1: 180, sweep: 0.05, decay: 0.09, gain: 0.45, attack: 0.002 });
    noise(o, { decay: 0.04, gain: 0.1, freq: 2600, q: 0.8 });
  },
};

let lastPlay = 0;

/** Play a sound at `volume` (0..1). Throttled so bursts of messages don't stack. */
export function playSound(id: SoundId, volume = 0.6, opts: { force?: boolean } = {}) {
  const now = Date.now();
  if (!opts.force && now - lastPlay < 700) return;
  lastPlay = now;
  const c = audio();
  if (!c) return;
  const v = Math.max(0, Math.min(1, volume));
  if (v === 0) return;
  try {
    const master = c.createGain();
    master.gain.value = 0.55 * v * v + 0.05 * v; // perceptual curve, soft ceiling
    const lp = c.createBiquadFilter();
    lp.type = "lowpass";
    lp.frequency.value = 6500;
    master.connect(lp).connect(c.destination);
    (VOICES[id] ?? VOICES.drop)({ c, out: master, t: c.currentTime + 0.01 });
    setTimeout(() => {
      try {
        master.disconnect();
        lp.disconnect();
      } catch {
        /* already gone */
      }
    }, 2000);
  } catch {
    /* audio unavailable — silent fallback */
  }
}
