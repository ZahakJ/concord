#!/usr/bin/env python3
"""Render the voice-room soundboard to frontend/src/assets/soundboard/*.ogg.

Every sound here is built from nothing: no recordings, no sample packs, no
other app's assets. Each is a small physical or spectral model of the real
thing, rendered offline at 48 kHz and encoded as mono Ogg Opus:

  airhorn    a diaphragm horn: a buzzing pulse source with pressure-driven
             pitch, clipped like a reed, rung through horn resonances
  drumroll   a snare roll: inharmonic membrane modes, snare-wire noise the
             membrane excites, double strokes with a crescendo, a crash at
             the end
  rimshot    "ba dum tss": two toms with tension pitch-drop, a kick, a crash
  trombone   a plunger-muted trombone: harmonics that brighten with loudness,
             a moving resonant lowpass for the plunger, lip vibrato
  applause   a crowd of individual clappers, each with its own hand-cavity
             resonance, tempo, distance and moment of stopping
  crickets   three field crickets at different distances: chirps of a few
             gliding 4-5 kHz pulses over a quiet night floor
  crash      a crash cymbal: a spectrally shaped noise wash that blooms
             upward, with a few hundred inharmonic partials for the shimmer
  slowclap   one person clapping, slowly, in a large empty hall
  dun        the dramatic sting: brass and low strings in octaves, timpani,
             a long last chord with a timpani roll and a cymbal swell
  ooh        a crowd going "ooh": two dozen formant voices with their own
             pitch contours, jitter, breath and timing

Randomness is seeded, so a run makes the same sounds every time (up to the
Opus encoder). Each sound is levelled to the same short-term loudness.

    python3 scripts/soundboard/make.py            # numpy, scipy, ffmpeg with libopus
    python3 scripts/soundboard/make.py --wav DIR  # also keep float32 renders
    python3 scripts/soundboard/make.py airhorn    # just one
"""

import argparse
import os
import subprocess
import sys

import numpy as np
from scipy import signal

SR = 48000
NYQ = SR / 2
HERE = os.path.dirname(os.path.abspath(__file__))
OUT = os.path.normpath(os.path.join(HERE, "..", "..", "frontend", "src", "assets", "soundboard"))

# Short-term (400 ms) RMS every sound is levelled to, and the peak none may pass.
TARGET_DB = -24.0
PEAK_MAX = 0.7


def secs(n):
    return int(round(n * SR))


def tvec(dur):
    return np.arange(secs(dur)) / SR


def hz(name):
    """'A4' -> 440.0, 'Eb3' -> 155.56. Equal temperament."""
    semis = {"C": -9, "D": -7, "E": -5, "F": -4, "G": -2, "A": 0, "B": 2}[name[0]]
    rest = name[1:]
    while rest and rest[0] in "#b":
        semis += 1 if rest[0] == "#" else -1
        rest = rest[1:]
    return 440.0 * 2 ** ((semis + 12 * (int(rest) - 4)) / 12)


# ---- filters -------------------------------------------------------------------


def bandpass(x, f, q):
    """RBJ bandpass, 0 dB at the centre: a resonant body for noise to ring in."""
    w = 2 * np.pi * min(f, NYQ * 0.95) / SR
    a = np.sin(w) / (2 * q)
    b = [a, 0, -a]
    den = [1 + a, -2 * np.cos(w), 1 - a]
    return signal.lfilter(b, den, x)


def lowpass(x, f, order=2):
    return signal.sosfilt(signal.butter(order, min(f, NYQ * 0.95), "low", fs=SR, output="sos"), x)


def highpass(x, f, order=2):
    return signal.sosfilt(signal.butter(order, f, "high", fs=SR, output="sos"), x)


def peak_eq(x, f, gain_db, q):
    """RBJ peaking EQ: lift or cut one region, as a horn's bore or a bell does."""
    A = 10 ** (gain_db / 40)
    w = 2 * np.pi * f / SR
    a = np.sin(w) / (2 * q)
    b = [1 + a * A, -2 * np.cos(w), 1 - a * A]
    den = [1 + a / A, -2 * np.cos(w), 1 - a / A]
    return signal.lfilter(b, den, x)


def lp2_response(freqs, fc, q):
    """|H| of a resonant two-pole lowpass at `freqs`, for cutoff `fc` (both can
    be arrays). Used to filter additive partials directly, sample by sample,
    without running a time-varying filter."""
    r = freqs / np.maximum(fc, 1.0)
    return 1.0 / np.sqrt((1 - r**2) ** 2 + (r / q) ** 2)


def formant_response(freqs, formants):
    """Spectral envelope of a cascade of vocal-tract resonances: (freq, bw, gain)."""
    h = np.zeros_like(freqs, dtype=float)
    for f, bw, g in formants:
        h += g / np.sqrt(1 + ((freqs - f) / (bw / 2)) ** 2)
    return h


# ---- building blocks -------------------------------------------------------------


def smooth_noise(n, rate, rng):
    """Band-limited random wobble (about `rate` Hz), unit RMS: for jitter."""
    k = max(2, int(n * rate / SR) + 3)
    pts = rng.standard_normal(k)
    x = np.interp(np.linspace(0, k - 1, n), np.arange(k), pts)
    return x / (np.std(x) + 1e-12)


def additive(f0, amps, phase_jitter=None, rng=None):
    """Sum harmonics of a time-varying f0. amps(k) -> per-sample amplitude array
    for harmonic k (or None to stop). Harmonics above Nyquist are dropped where
    they would alias, sample by sample."""
    phase = 2 * np.pi * np.cumsum(f0) / SR
    out = np.zeros(len(f0))
    k = 1
    while True:
        fk = k * f0
        if np.min(fk) >= NYQ * 0.92:
            break
        a = amps(k)
        if a is None:
            break
        a = a * (fk < NYQ * 0.92)
        off = rng.uniform(0, 2 * np.pi) if rng is not None else 0.0
        out += a * np.sin(k * phase + off)
        k += 1
    return out


def env_adsr(n, attack, release, curve=1.0):
    """Gate of n samples with a raised-cosine attack and release."""
    e = np.ones(n)
    na, nr = min(n, secs(attack)), min(n, secs(release))
    if na:
        e[:na] = (0.5 - 0.5 * np.cos(np.pi * np.arange(na) / na)) ** curve
    if nr:
        e[n - nr :] *= (0.5 + 0.5 * np.cos(np.pi * np.arange(nr) / nr)) ** curve
    return e


def shaped_noise(dur, gain_fn, rng, nfft=1024):
    """White noise given a time-varying spectrum: gain_fn(freqs[:,None], times[None,:])
    returns the magnitude envelope. STFT, multiply, inverse — the way to make a
    cymbal's wash bloom from the stick into the high shimmer."""
    n = secs(dur)
    x = rng.standard_normal(n + nfft)
    f, t, Z = signal.stft(x, fs=SR, nperseg=nfft, noverlap=nfft * 3 // 4)
    Z *= gain_fn(f[:, None], t[None, :])
    _, y = signal.istft(Z, fs=SR, nperseg=nfft, noverlap=nfft * 3 // 4)
    return y[:n]


def place(out, at, sig, gain=1.0):
    i = secs(at)
    if i >= len(out):
        return out
    j = min(len(out), i + len(sig))
    out[i:j] += gain * sig[: j - i]
    return out


def room(x, rt60=1.0, wet=0.25, predelay=0.015, damp=4000, early=(), seed=7, size_hint=1.0):
    """Reverb by convolution with a synthetic impulse: seeded noise decaying to
    -60 dB at rt60, darkened as it decays (air and soft walls eat the top
    first), with a few discrete early reflections so the room has walls."""
    rng = np.random.default_rng(seed)
    n = secs(rt60 * 1.1)
    t = np.arange(n) / SR

    # Each frequency decays at its own rate: the full rt60 below `damp`, ever
    # faster above it. Shaped in the STFT domain, so there are no crossover
    # filters whose phases could cancel into a sweeping notch.
    def decay(f, tt):
        rt = rt60 * np.minimum(1.0, (damp / np.maximum(f, 1.0)) ** 0.8)
        return np.exp(-6.9 * tt / rt)

    ir = shaped_noise(rt60 * 1.1, decay, rng, nfft=512)
    # Diffusion builds over the first ~40 ms rather than arriving fully dense.
    ir *= 1 - np.exp(-t / (0.012 * size_hint))
    for d, g in early:
        ir[secs(d)] += g * np.max(np.abs(ir[: secs(0.05)]))
    ir = np.concatenate([np.zeros(secs(predelay)), ir])
    ir /= np.sqrt(np.sum(ir**2)) + 1e-12
    tail = signal.fftconvolve(x, ir)
    dry = np.concatenate([x, np.zeros(len(tail) - len(x))])
    return dry + wet * tail * (np.sqrt(np.mean(x**2)) / (np.sqrt(np.mean(tail[: len(x)] ** 2)) + 1e-12))


# ---- percussion --------------------------------------------------------------------

# Circular membrane modes (Bessel zeros, relative to the (0,1) mode). A real
# drum's air loading pulls them toward harmonic; these are a tuned compromise.
MEMBRANE = [(1.0, 1.0, 1.0), (1.59, 0.55, 0.7), (2.14, 0.4, 0.55), (2.30, 0.3, 0.5),
            (2.65, 0.22, 0.4), (2.92, 0.16, 0.35), (3.16, 0.12, 0.3), (3.50, 0.08, 0.25)]
# Timpani: the kettle tunes the modes that matter to near 1 : 1.5 : 2 : 2.5.
KETTLE = [(1.0, 1.0, 1.0), (1.504, 0.65, 0.9), (1.742, 0.25, 0.5), (2.0, 0.4, 0.8),
          (2.245, 0.15, 0.45), (2.494, 0.22, 0.6), (2.8, 0.08, 0.35)]


def membrane(f0, dur, decay, rng, modes=MEMBRANE, drop=0.06, drop_t=0.05, vel=1.0):
    """A struck drumhead: inharmonic modes whose pitch falls as the head's
    tension relaxes after the strike (louder hits drop further), upper modes
    dying first. Mode amplitudes jitter per hit; no two hits are identical."""
    t = tvec(dur)
    bend = 1 + drop * vel * np.exp(-t / drop_t)
    out = np.zeros(len(t))
    for ratio, amp, dsc in modes:
        f = f0 * ratio * bend
        ph = 2 * np.pi * np.cumsum(f) / SR + rng.uniform(0, 2 * np.pi)
        a = amp * rng.uniform(0.7, 1.3) * (0.6 + 0.4 * vel) ** (ratio - 1)
        out += a * np.exp(-t / (decay * dsc)) * np.sin(ph)
    return out


def stick(dur, rng, bright=6000, decay=0.0025):
    """The stick's contact: a few milliseconds of bright noise."""
    n = secs(dur)
    x = rng.standard_normal(n) * np.exp(-np.arange(n) / secs(decay))
    return lowpass(highpass(x, 1200), bright)


def snare_hit(vel, rng, dur=0.45):
    """Membrane + the wires it throws against the bottom head + stick."""
    head = membrane(190 * rng.uniform(0.99, 1.01), dur, 0.11, rng, drop=0.04, vel=vel)
    t = tvec(dur)
    # The wires buzz for as long as the head moves them, a bit longer than the
    # fundamental, brighter when hit harder.
    wires = rng.standard_normal(len(t)) * (np.exp(-t / (0.06 + 0.1 * vel)) * (1 - np.exp(-t / 0.002)))
    wires = lowpass(highpass(wires, 1800), 4500 + 6000 * vel)
    wires = peak_eq(wires, 5200, 4, 1.2)
    x = 0.55 * head + (0.45 + 0.3 * vel) * wires / (np.std(wires[:secs(0.05)]) + 1e-9) * 0.25
    x += 0.35 * vel * stick(dur, rng, bright=5000 + 5000 * vel)
    return vel * x


def tom_hit(f0, vel, rng, dur=0.9, decay=0.28):
    head = membrane(f0, dur, decay, rng, drop=0.12, drop_t=0.06, vel=vel)
    # A little of the resonant shell and the far head.
    shell = bandpass(rng.standard_normal(secs(dur)) * np.exp(-tvec(dur) / 0.03), f0 * 2.6, 6)
    x = head + 0.12 * shell / (np.max(np.abs(shell)) + 1e-9) + 0.25 * vel * stick(dur, rng, 4500)
    return vel * x


def kick_hit(vel, rng, dur=0.7):
    t = tvec(dur)
    f = 48 + 70 * np.exp(-t / 0.035)
    body = np.sin(2 * np.pi * np.cumsum(f) / SR) * np.exp(-t / 0.22)
    beater = lowpass(rng.standard_normal(len(t)) * np.exp(-t / 0.004), 3500)
    return vel * (body + 0.25 * beater)


def cymbal(dur, rng, *, decay=1.6, bright=1.0, size=1.0, partials=260, bloom=0.03):
    """A crash or splash: a noise wash whose spectrum blooms upward after the
    stick (energy spreads from the bell into the edge), each band with its own
    decay, plus a few hundred inharmonic partials so it rings rather than hisses."""

    def spectrum(f, t):
        fz = np.maximum(f, 1.0)
        tilt = (fz / 4000) ** (0.15 * bright) * np.exp(-((350 * size / fz) ** 2))
        tilt *= np.exp(-(fz / (16000 * bright)) ** 2)
        tau = decay * (0.35 + 0.9 * np.exp(-((np.log(fz / (5500 / size))) ** 2) / 1.4))
        rise = 1 - np.exp(-t / (bloom * (fz / 3000) ** 0.5 + 1e-4))
        # The splash right after the stick dies fast; the wash under it lasts.
        return tilt * rise * np.exp(-t / tau) * (1 + 2.2 * np.exp(-t / (0.14 * size)))

    wash = shaped_noise(dur, spectrum, rng)
    t = tvec(dur)
    ring = np.zeros(len(t))
    fs = np.exp(rng.uniform(np.log(400 * size), np.log(15000), partials))
    for f in fs:
        tau = decay * rng.uniform(0.25, 1.0) * (3000 / f) ** 0.25
        ring += rng.uniform(0.3, 1) * (f / 3000) ** -0.2 * np.exp(-t / tau) * np.sin(
            2 * np.pi * f * (1 + 0.004 * np.exp(-t / 0.08)) * t + rng.uniform(0, 6.3))
    ring *= 1 - np.exp(-t / 0.004)
    attack = stick(dur, rng, 9000, 0.0015)
    x = wash / (np.std(wash[: secs(0.3)]) + 1e-9) + 0.55 * ring / (np.std(ring[: secs(0.3)]) + 1e-9)
    x = x + 0.8 * attack / (np.max(np.abs(attack)) + 1e-9)
    # Whatever is left at `dur` is damped out (a hand on the edge), not cut.
    return x * env_adsr(len(x), 0, 0.3 * dur)


def clap(rng, f_hand, q_hand, bright, dur=0.09):
    """One clap: the hands' air pushed out through a cavity. A burst of noise in
    a few quick pulses (palms do not meet all at once) through the cavity's
    resonance, plus the slap's direct broadband part."""
    n = secs(dur)
    t = np.arange(n) / SR
    burst = np.zeros(n)
    for k in range(rng.integers(2, 4)):
        d = rng.uniform(0, 0.0035) * k
        burst += (rng.uniform(0.5, 1) * np.exp(-np.maximum(t - d, 0) / rng.uniform(0.004, 0.009))
                  * (t >= d))
    noise = rng.standard_normal(n) * burst
    body = bandpass(noise, f_hand, q_hand) * 2.2
    body += 0.6 * bandpass(noise, f_hand * rng.uniform(1.6, 2.4), q_hand * 0.8)
    x = body + 0.5 * highpass(noise, 1500)
    return lowpass(x, bright)


# ---- the sounds --------------------------------------------------------------------


def airhorn():
    """A canned air horn. Gas through a diaphragm: the diaphragm slaps shut
    once per cycle, so the source is a buzzing pulse rich to 8 kHz, clipped
    hard. Pressure sets the pitch: it scoops up as the valve opens, wanders a
    little, and sags as the valve closes. Toot, toot, toooot."""
    rng = np.random.default_rng(11)
    blasts = [(0.0, 0.2), (0.3, 0.2), (0.6, 1.0)]
    total = 2.4
    out = np.zeros(secs(total))
    for i, (at, length) in enumerate(blasts):
        dur = length + 0.12
        t = tvec(dur)
        n = len(t)
        press = np.clip(t / 0.03, 0, 1) ** 0.7 * np.clip((length + 0.06 - t) / 0.07, 0, 1) ** 1.5
        wobble = 0.004 * smooth_noise(n, 9, rng) + 0.0015 * smooth_noise(n, 40, rng)
        f0 = 452 * (0.86 + 0.14 * press) * (1 + wobble)
        # Brighter at full pressure: the diaphragm's closed phase shortens.
        def amps(k, press=press):
            return press * (k ** -0.55) * np.exp(-k / (6 + 16 * press))
        x = additive(f0, amps, rng=rng)
        x = np.tanh(2.6 * x / (np.max(np.abs(x)) + 1e-9))
        # The bell and the can: two strong resonances and a nasal peak.
        x = peak_eq(x, 1350, 7, 2.5)
        x = peak_eq(x, 2700, 6, 3.0)
        x = peak_eq(x, 3900, 3, 4.0)
        x = highpass(x, 300)
        # Turbulence through the throat, pulsing with the diaphragm.
        breath = highpass(rng.standard_normal(n), 2500) * (0.5 + 0.5 * np.sin(2 * np.pi * np.cumsum(f0) / SR))
        x = x + 0.05 * breath * press
        x *= env_adsr(n, 0.008, 0.04)
        place(out, at, x, 1.0 if i == 2 else 0.9)
    out = lowpass(out, 9000)
    # Outdoors in a stadium: a short wash and a far slap back off the stands.
    out = room(out, rt60=1.4, wet=0.18, predelay=0.02, damp=3500, seed=12)
    echo = np.zeros_like(out)
    place(echo, 0.21, lowpass(out, 2500), 0.16)
    return out + echo


def drumroll():
    """A snare roll: double strokes, alternating hands, opening up from a soft
    buzz to a hard roll, then the accent, a kick and a crash."""
    rng = np.random.default_rng(21)
    roll_len = 2.3
    total = 4.2
    out = np.zeros(secs(total))
    t = 0.0
    i = 0
    while t < roll_len:
        prog = t / roll_len
        rate = 22 + 8 * prog  # strokes per second
        vel = 0.18 + 0.62 * prog**1.6
        # The second stroke of a double is the bounce: softer.
        v = vel * (1.0 if i % 2 == 0 else 0.72) * rng.uniform(0.9, 1.1)
        place(out, t + rng.normal(0, 0.002), snare_hit(min(v, 1.0), rng), 1.0)
        t += (1 / rate) * rng.uniform(0.94, 1.06)
        i += 1
    end = roll_len + 0.04
    place(out, end, snare_hit(1.0, rng), 1.1)
    place(out, end, kick_hit(1.0, rng, 0.9), 0.9)
    place(out, end + 0.004, cymbal(1.8, rng, decay=1.3, bright=1.0), 0.33)
    return room(out, rt60=0.9, wet=0.22, predelay=0.01, damp=3500, seed=22)


def rimshot():
    """Ba (high tom), dum (floor tom with the kick), tss (a crash, choked
    halfway through its ring the way a drummer leaves the joke hanging)."""
    rng = np.random.default_rng(31)
    out = np.zeros(secs(2.2))
    place(out, 0.0, tom_hit(hz("D3") * 1.0, 0.8, rng, decay=0.22), 1.0)
    place(out, 0.16, tom_hit(hz("A2") * 0.9, 0.95, rng, dur=1.0, decay=0.3), 1.05)
    place(out, 0.16, kick_hit(0.7, rng), 0.5)
    crash = cymbal(1.1, rng, decay=0.9, bright=1.1, size=0.85, bloom=0.02)
    place(out, 0.46, crash, 0.55)
    place(out, 0.46, kick_hit(0.85, rng), 0.75)
    place(out, 0.46, snare_hit(0.7, rng), 0.45)
    return room(out, rt60=0.8, wet=0.2, predelay=0.008, damp=4000, seed=32)


def brass(f0, loud, rng, *, mute_fc=None, mute_q=1.3, breath=0.02):
    """A lip-reed brass tone. Harmonic content follows loudness — brass gets
    brassier as it gets louder, which is most of what makes it sound blown and
    not keyed — and the bell lifts the 500 Hz-1.5 kHz region."""
    def amps(k):
        a = loud * np.exp(-(k - 1) / (0.7 + 7.5 * loud**1.4)) * (1 + 0.6 * (k == 2))
        if mute_fc is not None:
            a = a * lp2_response(k * f0, mute_fc, mute_q)
        return a
    x = additive(f0, amps, rng=rng)
    x = peak_eq(x, 1000, 4, 0.8)
    n = len(x)
    x += breath * loud * bandpass(rng.standard_normal(n), 1800, 0.8)
    return x


def trombone():
    """Wah, wah, wah, waaah. A plunger-muted trombone falling by semitones; the
    plunger opens on each note and closes after it, and the last note loses its
    nerve: wide vibrato, then a sag."""
    rng = np.random.default_rng(41)
    notes = [("D4", 0.0, 0.40), ("C#4", 0.48, 0.40), ("C4", 0.96, 0.40), ("B3", 1.44, 1.55)]
    total = 3.6
    n = secs(total)
    t = np.arange(n) / SR
    f0 = np.full(n, hz("D4"))
    loud = np.zeros(n)
    fc = np.full(n, 350.0)
    for name, at, length in notes:
        i, j = secs(at), min(n, secs(at + length))
        tt = t[i:j] - at
        last = name == "B3"
        f = hz(name) * 2 ** ((-35 * np.exp(-tt / 0.03)) / 1200)  # lips find the pitch from below
        if last:
            depth = 45 * np.clip((tt - 0.35) / 0.6, 0, 1)
            f = f * 2 ** ((depth * np.sin(2 * np.pi * 5.2 * tt)) / 1200)
            f = f * 2 ** ((-140 * np.clip((tt - 1.05) / 0.5, 0, 1) ** 2) / 1200)
        f0[i:j] = f
        # Legato: hold the pitch into the gap so the next note slides from it.
        if j < n:
            f0[j:] = f[-1]
        # Tongued attack, steady, tapered end.
        env = np.clip(tt / 0.035, 0, 1) * np.clip((length - tt) / (0.12 if not last else 0.45), 0, 1)
        loud[i:j] = np.maximum(loud[i:j], (0.85 if not last else 0.9) * env ** 0.8)
        # The plunger: closed (dark), opens through the note, closes at the end.
        op = np.sin(np.pi * np.clip(tt / length, 0, 1)) ** (0.8 if not last else 0.5)
        if last:
            op = op * (0.85 + 0.15 * np.sin(2 * np.pi * 2.6 * tt))
        fc[i:j] = 380 + 2300 * op
    loud = lowpass(loud, 40, order=1)
    fc = lowpass(fc, 30, order=1)
    f0 = lowpass(f0, 60, order=1)
    x = brass(f0, loud, rng, mute_fc=fc, mute_q=2.2, breath=0.03)
    return room(x, rt60=1.1, wet=0.25, predelay=0.015, damp=3000, seed=42)


def applause():
    """A room applauding. Forty people, each with their own hands (the cavity
    between palms sets a resonance from about 700 Hz to 2.5 kHz), their own
    tempo and their own moment of stopping; near ones bright and loud, far ones
    dark. It swells in over a second and thins out."""
    rng = np.random.default_rng(51)
    total = 4.2
    out = np.zeros(secs(total))
    for p in range(40):
        dist = rng.uniform(0.25, 1.0)
        f_hand = np.exp(rng.uniform(np.log(700), np.log(2500)))
        q_hand = rng.uniform(2.5, 7)
        rate = rng.uniform(3.4, 5.6)
        start = rng.uniform(0, 0.55) * rng.uniform(0.3, 1)
        stop = rng.uniform(2.3, 3.6)
        bright = 9000 - 5000 * dist
        t = start
        while t < stop:
            fade = np.clip((stop - t) / 0.7, 0, 1) ** 0.6 * np.clip((t - start + 0.15) / 0.5, 0, 1)
            g = fade * rng.uniform(0.75, 1.15) / (0.4 + dist) ** 1.4
            place(out, t, clap(rng, f_hand * rng.uniform(0.96, 1.04), q_hand, bright), g)
            t += (1 / rate) * rng.uniform(0.9, 1.1)
    out = highpass(out, 180)
    return room(out, rt60=1.7, wet=0.4, predelay=0.025, damp=3000, seed=52, size_hint=2)


def crickets():
    """Three field crickets at night. A chirp is a few pulses, each a tone near
    4.5 kHz that glides down a little as the wing closes; pulses come ~30 a
    second, chirps two or three a second, and each cricket keeps its own time."""
    rng = np.random.default_rng(61)
    total = 3.6
    n = secs(total)
    out = np.zeros(n)
    for carrier, gain, period, pulses, phase, damp in (
        (4650, 1.0, 0.46, 4, 0.05, 12000),
        (4380, 0.45, 0.39, 3, 0.22, 7000),
        (4950, 0.2, 0.53, 4, 0.33, 5000),
    ):
        t0 = phase
        voice = np.zeros(n)
        while t0 < total - 0.2:
            for p in range(pulses):
                d = rng.uniform(0.013, 0.018)
                tt = tvec(d + 0.004)
                f = carrier * rng.uniform(0.995, 1.005) * (1 - 0.035 * tt / d)
                ph = 2 * np.pi * np.cumsum(f) / SR
                env = np.clip(tt / 0.003, 0, 1) * np.clip((d - tt) / 0.006, 0, 1)
                # The teeth of the file: a fine roughness on the tone.
                env *= 1 - 0.2 * (0.5 + 0.5 * np.sin(2 * np.pi * 480 * tt))
                pulse = env * (np.sin(ph) + 0.12 * np.sin(2 * ph))
                lvl = 1 - 0.18 * p / pulses
                place(voice, t0 + p * rng.uniform(0.031, 0.036), pulse, lvl)
            t0 += period * rng.uniform(0.96, 1.04)
        out += gain * lowpass(voice, damp)
    # The night itself: a low, distant hush and the faintest high air.
    floor = lowpass(rng.standard_normal(n), 350, order=1) * 0.02 + highpass(rng.standard_normal(n), 6000) * 0.0015
    out = out + floor * env_adsr(n, 0.4, 0.5)
    out *= env_adsr(n, 0.05, 0.35)
    return room(out, rt60=0.6, wet=0.12, predelay=0.03, damp=6000, seed=62)


def crash():
    """One crash cymbal, hit hard and left to ring."""
    rng = np.random.default_rng(71)
    x = cymbal(3.6, rng, decay=1.4, bright=1.05, size=1.0, partials=320, bloom=0.035)
    return room(x, rt60=1.0, wet=0.15, predelay=0.01, damp=6000, seed=72)


def slowclap():
    """One person in an empty hall, clapping slowly. The hall does most of the
    talking: a long, dark tail and walls you can hear."""
    rng = np.random.default_rng(81)
    out = np.zeros(secs(4.8))
    for k, at in enumerate((0.0, 0.95, 1.85, 2.72)):
        c = clap(rng, 1050 * rng.uniform(0.97, 1.03), 4.5, 10000, dur=0.12)
        place(out, at, c, rng.uniform(0.92, 1.0) * (1.05 if k == 3 else 1.0))
    early = ((0.031, 0.5), (0.047, 0.4), (0.069, 0.33), (0.093, 0.25), (0.121, 0.2))
    return room(out, rt60=2.4, wet=0.85, predelay=0.02, damp=2600, early=early, seed=82, size_hint=3)


def dun():
    """Dun, dun, DUNNN. Two short stabs and a held chord a semitone-shaded lower,
    for brass and low strings in octaves, with timpani under the stabs and a
    roll and a cymbal swell under the last."""
    rng = np.random.default_rng(91)
    total = 3.8
    n = secs(total)
    out = np.zeros(n)
    stab = ["C2", "C3", "G3", "C4", "Eb4"]
    held = ["B1", "B2", "F3", "B3", "D4"]
    hits = [(0.0, 0.26, stab, 0.85), (0.42, 0.26, stab, 0.9), (0.9, 2.2, held, 1.0)]
    for at, length, chord, vel in hits:
        dur = length + 0.25
        tt = tvec(dur)
        m = len(tt)
        last = length > 1
        for name in chord:
            for player in range(3):
                f = hz(name) * 2 ** (rng.normal(0, 4) / 1200)
                f0 = f * (1 + 0.003 * smooth_noise(m, 5, rng))
                if last:
                    f0 *= 1 + 0.004 * np.sin(2 * np.pi * 5.0 * tt + rng.uniform(0, 6)) * np.clip((tt - 0.5) / 0.6, 0, 1)
                swell = 1 + (0.35 * np.clip((tt - 0.25) / 1.6, 0, 1) if last else 0)
                env = np.clip(tt / 0.02, 0, 1) ** 0.7 * np.clip((length - tt) / (0.08 if not last else 0.5), 0, 1)
                loud = vel * env * swell * (0.7 + 0.2 * np.exp(-tt / 0.08))
                lo = name in ("C2", "B1")
                tone = brass(f0, np.minimum(loud, 1.0), rng, breath=0.015)
                # Low strings double the bottom: a bowed saw, darker.
                if lo or name in ("C3", "B2"):
                    def samps(k, loud=loud):
                        return 0.6 * loud / k
                    bow = lowpass(additive(f0 * 2 ** (rng.normal(0, 6) / 1200), samps, rng=rng), 1400)
                    tone = tone + bow
                place(out, at + abs(rng.normal(0, 0.008)), tone, 0.22 if not lo else 0.3)
        # Timpani: tuned to the chord's root.
        root = hz("C2") if not last else hz("B1")
        place(out, at, membrane(root, 2.0, 0.9, rng, modes=KETTLE, drop=0.015, vel=vel), 1.2)
        if last:
            # A roll building under the held chord, and a cymbal swelling into it.
            t = 0.35
            while t < 2.0:
                v = 0.25 + 0.5 * (t / 2.0)
                place(out, at + t, membrane(root, 1.2, 0.7, rng, modes=KETTLE, drop=0.01, vel=v), 0.5 * v)
                t += 1 / 15 * rng.uniform(0.93, 1.07)
            sw = cymbal(2.4, rng, decay=4.0, bright=0.8, partials=150, bloom=0.4)
            ramp = np.clip(tvec(2.4) / 1.9, 0, 1) ** 2.2 * env_adsr(secs(2.4), 0.01, 0.35)
            place(out, at + 0.1, sw * ramp, 0.12)
    out = out * env_adsr(n, 0.001, 0.6)
    return room(out, rt60=2.2, wet=0.38, predelay=0.03, damp=2800, seed=92, size_hint=2.5)


# Vowel formants (Hz, bandwidth, relative gain), adult male. Women's and
# children's tracts are shorter: their formants sit ~15-20% higher.
VOWEL_U = [(320, 80, 1.0), (800, 90, 0.6), (2300, 140, 0.15), (3000, 200, 0.08)]
VOWEL_O = [(450, 80, 1.0), (850, 90, 0.75), (2400, 140, 0.18), (3100, 200, 0.08)]


def ooh():
    """A crowd going "ooooh": impressed, rising then falling. Each voice is a
    glottal source (harmonics falling ~12 dB/octave, with its own jitter and
    breath) shaped by a vowel moving from a closed oo toward an open oh and
    back, on its own pitch contour and its own timing."""
    rng = np.random.default_rng(101)
    total = 2.9
    n = secs(total)
    out = np.zeros(n)
    for v in range(26):
        female = v % 2 == 1
        base = rng.uniform(175, 245) if female else rng.uniform(95, 145)
        scale = rng.uniform(1.12, 1.22) if female else rng.uniform(0.95, 1.05)
        start = abs(rng.normal(0, 0.09))
        length = rng.uniform(1.6, 2.3)
        m = secs(length)
        tt = np.arange(m) / SR
        # Rise by ~4-7 semitones, then fall past the start: oOOOooh.
        peak_t = rng.uniform(0.32, 0.5)
        up = rng.uniform(4, 7)
        down = rng.uniform(5, 9)
        semis = np.where(tt < peak_t, up * np.sin(0.5 * np.pi * tt / peak_t) ** 2,
                         up - (up + down) * np.clip((tt - peak_t) / (length - peak_t), 0, 1) ** 1.3)
        f0 = base * 2 ** (semis / 12) * (1 + 0.006 * smooth_noise(m, 7, rng) + 0.002 * smooth_noise(m, 35, rng))
        loud = np.clip(tt / rng.uniform(0.08, 0.18), 0, 1) * np.clip((length - tt) / 0.6, 0, 1) ** 1.2
        loud *= 1 + 0.15 * np.exp(-((tt - peak_t) / 0.25) ** 2)
        openness = np.sin(np.pi * np.clip(tt / length, 0, 1)) ** 1.5 * rng.uniform(0.5, 0.9)
        def amps(k, f0=f0, loud=loud, openness=openness, scale=scale):
            fk = k * f0
            src = k ** -1.1
            hu = formant_response(fk, [(f * scale, b, g) for f, b, g in VOWEL_U])
            ho = formant_response(fk, [(f * scale, b, g) for f, b, g in VOWEL_O])
            return loud * src * ((1 - openness) * hu + openness * ho)
        voice = additive(f0, amps, rng=rng)
        # Breath, through roughly the same tract.
        br = rng.standard_normal(m) * loud
        br = bandpass(br, 900 * scale, 1.2) + 0.4 * bandpass(br, 2600 * scale, 2)
        voice = voice / (np.std(voice) + 1e-9) + 0.12 * br / (np.std(br) + 1e-9)
        dist = rng.uniform(0.3, 1.0)
        voice = lowpass(voice, 7000 - 3500 * dist)
        place(out, start, voice, 1 / (0.5 + dist))
    out = highpass(out, 90)
    return room(out, rt60=1.5, wet=0.32, predelay=0.02, damp=3200, seed=102, size_hint=2)


SOUNDS = {
    "airhorn": airhorn,
    "drumroll": drumroll,
    "rimshot": rimshot,
    "trombone": trombone,
    "applause": applause,
    "crickets": crickets,
    "crash": crash,
    "slowclap": slowclap,
    "dun": dun,
    "ooh": ooh,
}


def kweight(x):
    """Roughly the ITU-R BS.1770 K-weighting: low end rolled off, everything
    above ~1.5 kHz counted 4 dB louder, as an ear hears it. Without it a
    4.5 kHz cricket levelled by plain RMS comes out shrill next to a drum."""
    x = highpass(x, 60)
    A = 10 ** (4 / 40)
    w = 2 * np.pi * 1500 / SR
    a = np.sin(w) / 2 * np.sqrt(2)
    c = np.cos(w)
    b = [A * ((A + 1) + (A - 1) * c + 2 * np.sqrt(A) * a), -2 * A * ((A - 1) + (A + 1) * c),
         A * ((A + 1) + (A - 1) * c - 2 * np.sqrt(A) * a)]
    den = [(A + 1) - (A - 1) * c + 2 * np.sqrt(A) * a, 2 * ((A - 1) - (A + 1) * c),
           (A + 1) - (A - 1) * c - 2 * np.sqrt(A) * a]
    return signal.lfilter(b, den, x)


# Sounds that are quiet by nature sit under the common level.
TRIM_DB = {"crickets": -5.0, "slowclap": -1.0}


def finish(x, trim_db=0.0):
    """DC out, a soft knee on the peaks, trailing silence trimmed and the tail
    faded to true zero, then levelled: every sound lands at the same short-term
    loudness, and none peaks above PEAK_MAX."""
    x = x - np.mean(x)
    keep = np.nonzero(np.abs(x) > np.max(np.abs(x)) * 10 ** (-60 / 20))[0]
    x = x[: keep[-1] + 1]
    nf = min(len(x), secs(0.08))
    x[-nf:] *= np.cos(0.5 * np.pi * np.arange(nf) / nf) ** 2
    ni = secs(0.001)
    x[:ni] *= np.linspace(0, 1, ni)
    w = secs(0.4)
    k = kweight(x)
    c = np.concatenate([[0], np.cumsum(k**2)])
    st = np.max((c[w:] - c[:-w]) / w) if len(k) > w else np.mean(k**2)
    x = x * (10 ** ((TARGET_DB + trim_db) / 20) / np.sqrt(st))
    # Limit rather than scale down: a drum's transient should not make the
    # whole sound quieter than its neighbours.
    lim = PEAK_MAX * 0.8
    over = np.abs(x) > lim
    x[over] = np.sign(x[over]) * (lim + (PEAK_MAX - lim) * np.tanh((np.abs(x[over]) - lim) / (PEAK_MAX - lim)))
    return x


def encode(x, path, bitrate):
    """Mono Ogg Opus, VBR. No tags, so the bytes depend only on the sound."""
    subprocess.run(
        ["ffmpeg", "-v", "error", "-y", "-f", "f32le", "-ar", str(SR), "-ac", "1", "-i", "-",
         "-c:a", "libopus", "-b:a", f"{bitrate}k", "-vbr", "on", "-application", "audio",
         "-map_metadata", "-1", "-fflags", "+bitexact", "-flags", "+bitexact", path],
        input=x.astype("<f4").tobytes(), check=True)


# Noise-heavy sounds hold up at a lower rate; tonal ones get a little more.
BITRATE = {"applause": 28, "crickets": 24, "crash": 32, "slowclap": 24}


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--wav", help="also write raw float32 renders here")
    ap.add_argument("--out", default=OUT)
    ap.add_argument("only", nargs="*")
    args = ap.parse_args()
    os.makedirs(args.out, exist_ok=True)
    total = 0
    for name, build in SOUNDS.items():
        if args.only and name not in args.only:
            continue
        x = finish(build(), TRIM_DB.get(name, 0.0))
        path = os.path.join(args.out, name + ".ogg")
        encode(x, path, BITRATE.get(name, 32))
        if args.wav:
            os.makedirs(args.wav, exist_ok=True)
            x.astype("<f4").tofile(os.path.join(args.wav, name + ".f32"))
        size = os.path.getsize(path)
        total += size
        print(f"{name:10s} {len(x) / SR:5.2f}s  {size:6d} B", flush=True)
    print(f"{'total':10s}        {total:6d} B")
    return 0


if __name__ == "__main__":
    sys.exit(main())
