#!/usr/bin/env python3
"""Render Concord's interface sounds to frontend/src/assets/sounds/*.ogg.

Every sound here is synthesized from nothing: no samples, no recordings, no
other app's assets. Each one is a few struck partials (a felt mallet on a
tuned bar, roughly), with its own pitch glide and decay per partial, a soft
transient on the front, and a little room on the back, rendered offline at
48 kHz and encoded as Ogg Opus. Randomness (the room's noise) is seeded, so a
run makes the same sounds every time.

    python3 scripts/sounds/make.py            # needs numpy and ffmpeg (libopus)
    python3 scripts/sounds/make.py --wav DIR  # also keep float WAVs to listen to

The levels table at the bottom matches each sound's peak to the oscillator
chime it replaced, so nobody's volume setting changes meaning.
"""

import argparse
import os
import subprocess
import sys

import numpy as np

SR = 48000
HERE = os.path.dirname(os.path.abspath(__file__))
OUT = os.path.normpath(os.path.join(HERE, "..", "..", "frontend", "src", "assets", "sounds"))


def secs(n):
    return int(round(n * SR))


def note_hz(name):
    """'A4' -> 440.0, 'C#5' -> 554.37. Equal temperament."""
    names = {"C": -9, "D": -7, "E": -5, "F": -4, "G": -2, "A": 0, "B": 2}
    semis = names[name[0]]
    rest = name[1:]
    while rest and rest[0] in "#b":
        semis += 1 if rest[0] == "#" else -1
        rest = rest[1:]
    return 440.0 * 2 ** ((semis + 12 * (int(rest) - 4)) / 12)


# ---- building blocks ---------------------------------------------------------


def onepole(x, cutoff):
    """A gentle 6 dB/oct lowpass. Static cutoff; used on noise and the room."""
    a = np.exp(-2 * np.pi * cutoff / SR)
    y = np.empty_like(x)
    z = 0.0
    for i, v in enumerate(x):
        z = (1 - a) * v + a * z
        y[i] = z
    return y


def resonator(x, freq, q):
    """Two-pole bandpass: a tuned body for a noise burst to ring through."""
    r = np.exp(-np.pi * freq / (q * SR))
    c = 2 * r * np.cos(2 * np.pi * freq / SR)
    y = np.zeros_like(x)
    y1 = y2 = 0.0
    g = 1 - r
    for i, v in enumerate(x):
        y0 = g * v + c * y1 - r * r * y2
        y[i] = y0
        y2, y1 = y1, y0
    return y


def strike(freq, dur, *, partials, attack=0.004, decay=0.35, glide=None, detune_cents=3.0, sub=0.0, tremolo=None):
    """One struck note.

    partials: (ratio, level, decay scale). Upper partials die faster, which is
    what makes a struck tone start bright and settle warm: the filter sweep a
    real mallet makes, without a filter.
    glide: (start ratio, seconds) — the pitch slides from freq*start to freq,
    exponentially, so a note can lean into its pitch from above or below.
    Each partial is doubled a few cents apart for a slow beat (warmth).
    """
    n = secs(dur)
    t = np.arange(n) / SR
    f = np.full(n, float(freq))
    if glide:
        start, tg = glide
        f = freq * start ** np.exp(-t / max(tg / 4, 1e-4))
    out = np.zeros(n)
    for ratio, level, dscale in partials:
        tau = decay * dscale
        amp = level * np.exp(-t / tau)
        for cents in ((-detune_cents, detune_cents) if detune_cents else (0.0,)):
            ph = 2 * np.pi * np.cumsum(f * ratio * 2 ** (cents / 1200)) / SR
            out += amp * np.sin(ph) / (2 if detune_cents else 1)
    if sub:
        ph = 2 * np.pi * np.cumsum(f * 0.5) / SR
        out += sub * np.exp(-t / (decay * 0.8)) * np.sin(ph)
    # Raised-cosine attack: soft enough that nothing clicks, fast enough to
    # read as struck rather than swelled.
    na = max(1, secs(attack))
    out[:na] *= 0.5 - 0.5 * np.cos(np.pi * np.arange(na) / na)
    if tremolo:
        rate, depth = tremolo
        out *= 1 - depth * (0.5 - 0.5 * np.cos(2 * np.pi * rate * t))
    return out


def tap(dur, freq, q=6.0, level=1.0, seed=1, cutoff=6000):
    """A soft transient: a few milliseconds of noise rung through a tuned body.
    The click of a key, not the snap of a digital edge."""
    rng = np.random.default_rng(seed)
    n = secs(dur)
    burst = rng.standard_normal(n) * np.exp(-np.arange(n) / secs(0.0025))
    body = resonator(onepole(burst, cutoff), freq, q)
    body /= np.max(np.abs(body)) + 1e-12
    return level * body


def air(dur, cutoff, rise=True, level=1.0, seed=2):
    """Filtered noise swelling in (or out): the breath under a gesture."""
    rng = np.random.default_rng(seed)
    n = secs(dur)
    x = onepole(onepole(rng.standard_normal(n), cutoff), cutoff)
    x /= np.max(np.abs(x)) + 1e-12
    shape = np.sin(np.pi * np.linspace(0, 1, n)) ** 2
    shape *= np.linspace(0.4, 1, n) if rise else np.linspace(1, 0.4, n)
    return level * x * shape


def room(x, seconds=0.8, wet=0.2, damp=3000, predelay=0.012, seed=7):
    """A small, dark room by convolution: decaying noise, low-passed so the
    tail is wood and plaster rather than a spring, with a few early
    reflections so it has walls."""
    rng = np.random.default_rng(seed)
    n = secs(seconds)
    t = np.arange(n) / SR
    ir = rng.standard_normal(n) * np.exp(-6.9 * t / seconds)  # -60 dB at `seconds`
    ir = onepole(ir, damp)
    for d, g in ((0.007, 0.5), (0.013, 0.35), (0.021, 0.25)):
        ir[secs(d)] += g
    ir = np.concatenate([np.zeros(secs(predelay)), ir])
    ir /= np.sqrt(np.sum(ir**2))
    size = len(x) + len(ir) - 1
    nfft = 1 << (size - 1).bit_length()
    tail = np.fft.irfft(np.fft.rfft(x, nfft) * np.fft.rfft(ir, nfft), nfft)[:size]
    dry = np.concatenate([x, np.zeros(len(ir) - 1)])
    return dry + wet * tail * (np.max(np.abs(x)) / (np.max(np.abs(tail)) + 1e-12))


def mix(length, *parts):
    """Sum (start seconds, signal) pairs into one buffer `length` seconds long."""
    out = np.zeros(secs(length))
    for at, sig in parts:
        i = secs(at)
        j = min(len(out), i + len(sig))
        out[i:j] += sig[: j - i]
    return out


def finish(x, peak, fade=0.03, end=None):
    """DC out, a breath of saturation to round the peaks, the tail faded to true
    silence (so a loop or a quick repeat never clicks), and the level set."""
    x = x - np.mean(x)
    x = np.tanh(1.2 * x / (np.max(np.abs(x)) + 1e-12)) / np.tanh(1.2)
    if end is not None:
        x = x[: secs(end)]
    # Trim what is below -55 dB, then fade the last `fade` seconds.
    keep = np.nonzero(np.abs(x) > 10 ** (-55 / 20))[0]
    x = x[: (keep[-1] + 1) if len(keep) else 1]
    nf = min(len(x), secs(fade))
    x[-nf:] *= np.cos(0.5 * np.pi * np.arange(nf) / nf) ** 2
    ni = secs(0.0015)
    x[:ni] *= np.linspace(0, 1, ni)
    return peak * x / (np.max(np.abs(x)) + 1e-12)


# ---- timbres -------------------------------------------------------------------

# A felt mallet on a wooden bar: strong fundamental, a little octave, a faint
# inharmonic tine that is gone in a few tens of milliseconds.
FELT = [(1, 1.0, 1.0), (2, 0.16, 0.45), (3, 0.05, 0.3), (4.17, 0.05, 0.12)]
# Glassier, for the high and quiet cues.
GLASS = [(1, 1.0, 1.0), (2.0, 0.22, 0.5), (3.01, 0.08, 0.3), (5.43, 0.04, 0.12)]
# A small bell: the minor-third-ish partial (2.4) is what says "bell".
BELL = [(1, 1.0, 1.0), (2.0, 0.35, 0.7), (2.4, 0.18, 0.5), (3.0, 0.12, 0.35), (4.5, 0.06, 0.2), (5.95, 0.04, 0.12)]
# A marimba bar is tuned so its second mode sits two octaves up (ratio ~4).
MARIMBA = [(1, 1.0, 1.0), (3.98, 0.22, 0.25), (9.2, 0.05, 0.08)]
# Odd harmonics, rolled off: a square wave with its corners sanded.
ROUNDED = [(1, 1.0, 1.0), (3, 0.2, 0.6), (5, 0.07, 0.4), (7, 0.03, 0.3)]


# ---- the sounds ----------------------------------------------------------------


def join():
    # Rising: D4 leaning up into A4, then a faint D5 at the top. Air swells in.
    a = strike(note_hz("D4"), 0.9, partials=FELT, decay=0.32, sub=0.25, glide=(0.97, 0.05))
    b = strike(note_hz("A4"), 1.1, partials=FELT, decay=0.42, sub=0.15, glide=(0.94, 0.07))
    c = strike(note_hz("D5"), 0.9, partials=GLASS, decay=0.3)
    x = mix(1.4, (0, a), (0.085, 0.95 * b), (0.17, 0.22 * c), (0, air(0.28, 1800, rise=True, level=0.05)))
    return room(x, 0.9, 0.22, 3200)


def leave():
    # Falling: A4 sagging down into D4, then a soft A3 underneath. Darker room.
    a = strike(note_hz("A4"), 0.8, partials=FELT, decay=0.3, sub=0.1, glide=(1.03, 0.05))
    b = strike(note_hz("D4"), 1.2, partials=FELT, decay=0.45, sub=0.25, glide=(1.06, 0.09))
    c = strike(note_hz("A3"), 1.0, partials=FELT, decay=0.4, sub=0.2)
    x = mix(1.5, (0, a), (0.12, 0.85 * b), (0.22, 0.3 * c), (0, air(0.3, 1200, rise=False, level=0.04)))
    return room(x, 1.1, 0.24, 2200, seed=8)


def _switch(lo, hi, down, dur, decay, body_hz, sub):
    """The mute family: a key's click, then a tone that slides a fourth.
    `down` slides hi->lo (off); its mirror slides lo->hi (on)."""
    target, start = (lo, hi / lo) if down else (hi, lo / hi)
    tone = strike(target, dur, partials=FELT, decay=decay, glide=(start, 0.06), sub=sub, detune_cents=2)
    click = tap(0.03, body_hz, q=5, level=0.35, seed=3 if down else 4)
    return room(mix(dur, (0, click), (0.004, tone)), 0.35, 0.12, 3500, seed=9)


def mute_on():
    return _switch(note_hz("C5"), note_hz("F5"), True, 0.22, 0.06, 2400, 0.0)


def mute_off():
    return _switch(note_hz("C5"), note_hz("F5"), False, 0.22, 0.06, 2400, 0.0)


def deafen_on():
    # The same gesture an octave down, a touch longer, with weight under it.
    return _switch(note_hz("C4"), note_hz("F4"), True, 0.3, 0.085, 1300, 0.35)


def deafen_off():
    return _switch(note_hz("C4"), note_hz("F4"), False, 0.3, 0.085, 1300, 0.35)


def dropped():
    # Something that happened to you: three notes down a D minor triad, the
    # last one low and long, the room darker still.
    notes = [("A4", 0.0, 0.26, 0.9), ("F4", 0.12, 0.28, 0.9), ("D4", 0.24, 0.55, 1.0)]
    parts = [(at, lvl * strike(note_hz(n), 1.3, partials=FELT, decay=d, sub=0.25)) for n, at, d, lvl in notes]
    low = strike(note_hz("D3"), 1.2, partials=FELT, decay=0.5, detune_cents=0)
    x = mix(1.8, *parts, (0.24, 0.35 * low))
    return room(x, 1.3, 0.26, 1700, seed=10)


def share():
    # Someone put a screen up: a light glassy upward step, high and short.
    a = strike(note_hz("E5"), 0.6, partials=GLASS, decay=0.16)
    b = strike(note_hz("B5"), 0.8, partials=GLASS, decay=0.24, glide=(0.97, 0.04))
    return room(mix(0.95, (0, a), (0.075, b)), 0.7, 0.2, 4000, seed=11)


def mention():
    # The brightest of the received cues: A5 with an octave shimmer.
    x = strike(note_hz("A5"), 0.55, partials=GLASS, decay=0.17)
    x += 0.12 * strike(note_hz("A6"), 0.55, partials=[(1, 1, 1)], decay=0.1)
    return room(x, 0.5, 0.16, 4500, seed=12)


def message():
    # Lower and duller than the mention, and shorter: present, not calling.
    x = strike(note_hz("E5"), 0.4, partials=FELT, decay=0.11)
    return room(x, 0.4, 0.12, 3500, seed=13)


def dm():
    # Two notes up a fifth, quick: a voice turning toward you.
    a = strike(note_hz("D5"), 0.45, partials=FELT, decay=0.1)
    b = strike(note_hz("A5"), 0.6, partials=GLASS, decay=0.18, glide=(0.97, 0.04))
    return room(mix(0.7, (0, a), (0.1, b)), 0.5, 0.16, 4000, seed=14)


def arrive():
    # Barely there: one soft C5, half the length of the message cue.
    return room(strike(note_hz("C5"), 0.28, partials=FELT, decay=0.06), 0.3, 0.1, 3000, seed=15)


def send():
    # A puff of air lifting off, and a small high tap where it lands.
    puff = air(0.07, 5000, rise=True, level=0.5, seed=5)
    tip = strike(note_hz("E6"), 0.16, partials=GLASS, decay=0.035, glide=(0.9, 0.03))
    return room(mix(0.2, (0, puff), (0.045, tip)), 0.25, 0.08, 5000, seed=16)


def tick():
    # A small wooden tock. Thirty-odd milliseconds of body, no pitch to speak of.
    x = tap(0.05, 1900, q=9, seed=6) + 0.4 * tap(0.05, 3300, q=7, seed=7)
    return room(x, 0.2, 0.06, 5000, seed=17)


def nope():
    # Down a minor third, soft: "no", not a scold.
    a = strike(note_hz("G4"), 0.35, partials=FELT, decay=0.07)
    b = strike(note_hz("E4"), 0.45, partials=FELT, decay=0.12, glide=(1.02, 0.04))
    return room(mix(0.5, (0, a), (0.09, b)), 0.35, 0.12, 3000, seed=18)


def done():
    # Up a fourth, the second note settling: the nope's other half.
    a = strike(note_hz("E5"), 0.3, partials=FELT, decay=0.06)
    b = strike(note_hz("A5"), 0.45, partials=GLASS, decay=0.12, glide=(0.98, 0.03))
    return room(mix(0.5, (0, a), (0.07, 0.85 * b)), 0.35, 0.12, 4000, seed=19)


# Ringtones. App.svelte plays one every 2.4 s while a call rings, so each must
# be fully silent by then: 2.2 s is the hard end, and finish() fades the tail.
RING_END = 2.2


def ring_classic():
    # A telephone's trill, rounded: two bursts of a warm bell dyad with an
    # 18 Hz flutter, which is the whole of what makes a ring sound like a ring.
    def burst():
        d = strike(note_hz("D5"), 0.6, partials=BELL, decay=0.2, tremolo=(18, 0.55))
        a = strike(note_hz("F#5"), 0.6, partials=BELL, decay=0.2, tremolo=(18, 0.55))
        return 0.6 * d + 0.5 * a
    return room(mix(1.6, (0, burst()), (0.5, burst())), 0.8, 0.2, 3500, seed=20)


def ring_digital():
    # Three rounded pulses, the last one up a fourth.
    def p(n, d=0.07):
        return strike(note_hz(n), 0.3, partials=ROUNDED, decay=d, detune_cents=0)
    return room(mix(1.0, (0, p("A5")), (0.14, p("A5")), (0.28, p("D6", 0.12))), 0.5, 0.16, 4500, seed=21)


def ring_chime():
    # Four bells up a C major arpeggio, the last allowed to ring.
    notes = [("C5", 0.0, 0.3), ("E5", 0.13, 0.3), ("G5", 0.26, 0.35), ("C6", 0.39, 0.6)]
    parts = [(at, strike(note_hz(n), 1.4, partials=BELL, decay=d)) for n, at, d in notes]
    return room(mix(1.9, *parts), 1.0, 0.24, 3500, seed=22)


def ring_marimba():
    # G4 C5 E5 C5 on a marimba, quick, with the bars' own two-octave overtone.
    notes = [("G4", 0.0), ("C5", 0.12), ("E5", 0.24), ("C5", 0.42)]
    parts = [(at, strike(note_hz(n), 0.7, partials=MARIMBA, decay=0.16, sub=0.1)) for n, at in notes]
    return room(mix(1.2, *parts), 0.6, 0.18, 3200, seed=23)


def ring_pulse():
    # Two slow, low swells, for whoever wants a ring that hums rather than chimes.
    def swell():
        x = strike(note_hz("D4"), 0.55, partials=FELT, decay=0.22, attack=0.05, sub=0.5)
        return x * np.sin(np.pi * np.linspace(0, 1, len(x))) ** 0.5
    return room(mix(1.4, (0, swell()), (0.62, swell())), 0.7, 0.2, 2500, seed=24)


# name -> (builder, peak). Peaks match the oscillator chimes these replace,
# measured from an offline render of the old synthesis, so the volume slider
# means what it meant.
SOUNDS = {
    "join": (join, 0.25),
    "leave": (leave, 0.22),
    "mute-on": (mute_on, 0.06),
    "mute-off": (mute_off, 0.06),
    "deafen-on": (deafen_on, 0.07),
    "deafen-off": (deafen_off, 0.07),
    "dropped": (dropped, 0.22),
    "share": (share, 0.08),
    "mention": (mention, 0.1),
    "message": (message, 0.07),
    "dm": (dm, 0.11),
    "arrive": (arrive, 0.035),
    "send": (send, 0.045),
    "tick": (tick, 0.035),
    "nope": (nope, 0.06),
    "done": (done, 0.05),
    "ring-classic": (ring_classic, 0.22),
    "ring-digital": (ring_digital, 0.09),
    "ring-chime": (ring_chime, 0.14),
    "ring-marimba": (ring_marimba, 0.14),
    "ring-pulse": (ring_pulse, 0.14),
}


def encode(x, path):
    """Mono Ogg Opus, VBR. No tags, so the bytes depend only on the sound."""
    subprocess.run(
        ["ffmpeg", "-v", "error", "-y", "-f", "f32le", "-ar", str(SR), "-ac", "1", "-i", "-",
         "-c:a", "libopus", "-b:a", "32k", "-vbr", "on", "-application", "audio",
         "-map_metadata", "-1", "-fflags", "+bitexact", "-flags", "+bitexact", path],
        input=x.astype("<f4").tobytes(), check=True)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--wav", help="also write raw float32 renders here")
    ap.add_argument("--out", default=OUT)
    ap.add_argument("only", nargs="*")
    args = ap.parse_args()
    os.makedirs(args.out, exist_ok=True)
    total = 0
    for name, (build, peak) in SOUNDS.items():
        if args.only and name not in args.only:
            continue
        x = finish(build(), peak, end=RING_END if name.startswith("ring-") else None)
        path = os.path.join(args.out, name + ".ogg")
        encode(x, path)
        if args.wav:
            os.makedirs(args.wav, exist_ok=True)
            x.astype("<f4").tofile(os.path.join(args.wav, name + ".f32"))
        size = os.path.getsize(path)
        total += size
        print(f"{name:13s} {len(x) / SR:5.2f}s  {size:6d} B")
    print(f"{'total':13s}        {total:6d} B")
    return 0


if __name__ == "__main__":
    sys.exit(main())
