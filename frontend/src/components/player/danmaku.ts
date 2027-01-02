import { useEffect, useState } from 'react';
import { desktopBridge, isMyGoDesktop, onDesktopEvent } from '../../lib/bridge';
import type { PlaybackClock } from './usePlayer';

/** How 弹幕 look; 0 or missing is the default. */
export interface DanmakuStyle {
  size?: number;
  opacity?: number;
  speed?: number;
  area?: number;
  hideScroll?: boolean;
  hideTop?: boolean;
  hideBottom?: boolean;
  words?: string[];
}

export interface DanmakuState {
  path: string;
  server: boolean;
  on: boolean;
  style: DanmakuStyle;
  phase: '' | 'matching' | 'loading' | 'ready' | 'none' | 'error';
  error?: string;
  anime?: string;
  episode?: string;
  file?: string;
  count: number;
  offsetMs: number;
  query: string;
  rev: number;
}

export interface DanmakuComment {
  t: number;
  /** 1 flies, 4 stands at the bottom, 5 at the top. */
  m: number;
  c: number;
  s: string;
}

export const DANMAKU_DEFAULTS = { size: 100, opacity: 80, speed: 100, area: 50 };

/** The 弹幕 state, live (null in the browser preview and before it is known). */
export function useDanmaku(): DanmakuState | null {
  const [st, setSt] = useState<DanmakuState | null>(null);
  useEffect(() => {
    if (!isMyGoDesktop()) return;
    let live = true;
    let heard = false;
    const off = onDesktopEvent<DanmakuState>('myplayergo:danmaku', (s) => {
      heard = true;
      setSt(s);
    });
    void desktopBridge
      .danmakuGet()
      .then((s) => live && !heard && setSt(s))
      .catch(() => {});
    return () => {
      live = false;
      off();
    };
  }, []);
  return st;
}

/** Whether comments show over the film at path now. */
export function danmakuShows(st: DanmakuState | null, path: string): boolean {
  return Boolean(st && st.on && st.phase === 'ready' && st.count > 0 && st.path === path);
}

/** A flying comment crosses the picture in this many seconds, at 100%. */
const CROSS = 10;
/** A standing one stays this long. */
const STAY = 4.5;
const GAP = 48;
/** Comments are put up this much ahead of their time. */
const AHEAD = 0.6;

interface Live {
  el: HTMLElement;
  anim: Animation;
  t: number;
}

interface Lane {
  /** When its last comment started, its width, and how long it crosses. */
  t: number;
  w: number;
}

/**
 * Draws the comments. Each one is an element the compositor moves by
 * itself (a Web Animation on transform), at the display's rate; this page
 * only works four times a second, to put up the next ones and to keep
 * them on the film's clock. A flying comment without a free lane is left
 * out: they never cover each other. Standing ones take a lane of their own
 * while there is one.
 */
export class DanmakuEngine {
  private list: DanmakuComment[] = [];
  private next = 0;
  private live = new Set<Live>();
  private fly: Lane[] = [];
  private top: number[] = [];
  private bottom: number[] = [];
  private last = -1;
  private running = false;
  private rate = 1;
  private appliedRate = 1;
  private jumpSeq = -1;
  private style: Required<DanmakuStyle> = { ...DANMAKU_DEFAULTS, hideScroll: false, hideTop: false, hideBottom: false, words: [] };
  private w = 0;
  private h = 0;
  private font = 28;
  private laneH = 38;
  private pen: CanvasRenderingContext2D | null = document.createElement('canvas').getContext('2d');
  private family = '';

  constructor(private root: HTMLElement) {}

  setList(list: DanmakuComment[]) {
    this.list = list;
    this.reset();
  }

  setStyle(s: DanmakuStyle) {
    this.style = {
      size: s.size || DANMAKU_DEFAULTS.size,
      opacity: s.opacity || DANMAKU_DEFAULTS.opacity,
      speed: s.speed || DANMAKU_DEFAULTS.speed,
      area: s.area || DANMAKU_DEFAULTS.area,
      hideScroll: Boolean(s.hideScroll),
      hideTop: Boolean(s.hideTop),
      hideBottom: Boolean(s.hideBottom),
      words: (s.words ?? []).map((x) => x.toLowerCase()),
    };
    this.root.style.opacity = String(this.style.opacity / 100);
    this.measure();
    this.reset();
  }

  /** The picture's size changed. */
  resize() {
    const w = this.root.clientWidth;
    const h = this.root.clientHeight;
    if (w === this.w && h === this.h) return;
    this.w = w;
    this.h = h;
    this.measure();
    this.reset();
  }

  private measure() {
    this.font = Math.round(Math.max(14, Math.min(64, this.h * 0.043)) * (this.style.size / 100));
    this.laneH = Math.round(this.font * 1.36);
    this.family = getComputedStyle(this.root).fontFamily;
    this.root.style.fontSize = `${this.font}px`;
    this.root.style.lineHeight = `${this.laneH}px`;
    const lanes = Math.max(1, Math.floor((this.h * (this.style.area / 100)) / this.laneH));
    this.fly = Array.from({ length: lanes }, () => ({ t: -Infinity, w: 0 }));
    this.top = Array.from({ length: lanes }, () => -Infinity);
    this.bottom = Array.from({ length: Math.max(1, Math.floor(lanes / 2)) }, () => -Infinity);
  }

  private reset() {
    for (const l of this.live) l.anim.cancel();
    this.live.clear();
    this.root.replaceChildren();
    for (const l of this.fly) l.t = -Infinity;
    this.top.fill(-Infinity);
    this.bottom.fill(-Infinity);
    this.last = -1;
  }

  private get cross() {
    return CROSS / (this.style.speed / 100);
  }

  /** Called on clock changes and four times a second: now is the film's time less the offset. */
  tick(now: number, running: boolean, rate: number, jumpSeq?: number) {
    if (this.w < 40 || this.h < 40) {
      this.resize();
      if (this.w < 40 || this.h < 40) return;
    }
    const seqChanged = jumpSeq !== undefined && this.jumpSeq >= 0 && jumpSeq !== this.jumpSeq;
    const jumped = this.last < 0 || seqChanged || now < this.last - 1.5 || now > this.last + 2 + Math.max(rate, this.rate);
    if (jumpSeq !== undefined) this.jumpSeq = jumpSeq;
    if (jumped) {
      this.reset();
      // Those already on their way come too, where they would be by now.
      this.next = this.find(now - this.cross);
      this.running = running;
      this.rate = rate;
      this.appliedRate = rate;
    }
    let driftMs = 0;
    let hardResync = false;
    let targetRate = rate;
    if (!jumped) {
      const sampled = this.sampleDrift(now);
      if (sampled !== null) {
        driftMs = sampled;
        if (Math.abs(driftMs) > 1500) {
          hardResync = true;
          for (const x of this.live) x.anim.currentTime = (now - x.t) * 1000;
          driftMs = 0;
          targetRate = rate;
        } else if (running) {
          const wasAdjusting = Math.abs(this.appliedRate - rate) > 0.015;
          if (Math.abs(driftMs) > (wasAdjusting ? 20 : 45)) {
            const factor = Math.max(0.75, Math.min(1.35, 1 + (driftMs / 1000) * 0.65));
            targetRate = rate * factor;
          }
        }
      }
    }
    const runningChanged = !jumped && running !== this.running;
    const rateChanged = !jumped && (hardResync || Math.abs(targetRate - this.appliedRate) > 0.015 || (targetRate === rate && this.appliedRate !== rate));
    this.last = now;
    this.running = running;
    this.rate = rate;
    if (runningChanged || rateChanged) {
      this.appliedRate = targetRate;
      for (const l of this.live) {
        if (rateChanged) this.setAnimRate(l.anim, targetRate);
        if (runningChanged) {
          if (running) l.anim.play();
          else l.anim.pause();
        }
      }
    }
    const visualNow = !jumped && this.live.size > 0 ? now - driftMs / 1000 : now;
    const until = visualNow + AHEAD * Math.max(1, rate);
    while (this.next < this.list.length && this.list[this.next].t <= until) this.put(this.list[this.next++], visualNow);
  }

  private sampleDrift(now: number): number | null {
    let fallback: number | null = null;
    for (const l of this.live) {
      if (l.anim.currentTime == null) continue;
      const at = Number(l.anim.currentTime);
      const drift = (now - l.t) * 1000 - at;
      if (at >= 0) return drift;
      if (fallback === null) fallback = drift;
    }
    return fallback;
  }

  private setAnimRate(anim: Animation, rate: number) {
    if (typeof anim.updatePlaybackRate === 'function') anim.updatePlaybackRate(rate);
    else anim.playbackRate = rate;
  }

  private find(t: number): number {
    let lo = 0;
    let hi = this.list.length;
    while (lo < hi) {
      const mid = (lo + hi) >> 1;
      if (this.list[mid].t < t) lo = mid + 1;
      else hi = mid;
    }
    return lo;
  }

  private put(c: DanmakuComment, now: number) {
    const s = this.style;
    if (c.m === 1 ? s.hideScroll : c.m === 5 ? s.hideTop : s.hideBottom) return;
    if (s.words.length) {
      const low = c.s.toLowerCase();
      if (s.words.some((w) => low.includes(w))) return;
    }
    const stands = c.m !== 1;
    if (stands && c.t + STAY < now) return;
    let y = -1;
    let w = 0;
    if (stands) {
      const lanes = c.m === 5 ? this.top : this.bottom;
      const free = (i: number) => lanes[i] <= c.t;
      // Where the last flying one has nearly gone, else over them.
      const clear = (i: number) => c.m !== 5 || this.fly[i].t + this.cross * 0.8 <= c.t;
      let i = lanes.findIndex((_, k) => free(k) && clear(k));
      if (i < 0) i = lanes.findIndex((_, k) => free(k));
      if (i < 0) return;
      lanes[i] = c.t + STAY;
      y = c.m === 5 ? i * this.laneH : this.h - (i + 1) * this.laneH - Math.round(this.h * 0.06);
    } else {
      if (this.pen) {
        this.pen.font = `600 ${this.font}px ${this.family}`;
        w = Math.ceil(this.pen.measureText(c.s).width) + 4;
      } else w = c.s.length * this.font;
      const D = this.cross;
      const v = (this.w + w) / D;
      const fits = (l: Lane) => {
        if (l.t === -Infinity) return true;
        const lv = (this.w + l.w) / D;
        // The one before is wholly in, and gone before this one gets there.
        return c.t >= l.t + (l.w + GAP) / lv && c.t + this.w / v >= l.t + D;
      };
      // Not under one that still stands when this one reaches the middle.
      let i = this.fly.findIndex((l, k) => fits(l) && this.top[k] <= c.t + D * 0.25);
      if (i < 0) i = this.fly.findIndex(fits);
      if (i < 0) return;
      this.fly[i] = { t: c.t, w };
      y = i * this.laneH;
      if (c.t + D < now) return;
    }
    const el = document.createElement('span');
    el.textContent = c.s;
    el.className = stands ? 'dm dm-still' : 'dm';
    el.style.top = `${y}px`;
    if (c.c !== 0xffffff) el.style.color = `#${c.c.toString(16).padStart(6, '0')}`;
    if (c.c < 0x303030) el.dataset.dark = '';
    this.root.appendChild(el);
    const anim = stands
      ? el.animate([{ opacity: 1 }, { opacity: 1 }], { duration: STAY * 1000 })
      : el.animate([{ transform: `translate3d(${this.w}px,0,0)` }, { transform: `translate3d(${-w}px,0,0)` }], { duration: this.cross * 1000, fill: 'both' });
    const l: Live = { el, anim, t: c.t };
    anim.onfinish = () => {
      this.live.delete(l);
      el.remove();
    };
    this.live.add(l);
    anim.playbackRate = this.appliedRate;
    anim.currentTime = (now - c.t) * 1000;
    if (!this.running) anim.pause();
  }

  /** How many are up (tests). */
  get count() {
    return this.live.size;
  }

  dispose() {
    this.reset();
  }
}

/** The clock's rate as the comments run: 0 while it stands. */
export function clockState(c: PlaybackClock): { now: number; running: boolean; rate: number; jumpSeq: number } {
  return { now: c.now(), running: c.running, rate: c.rate || 1, jumpSeq: c.jumpSeq };
}
