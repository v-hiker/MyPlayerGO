import React, { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { useT } from '../../i18n';
import { Glyph, Icon } from '../icons/Icon';
import { usePresence } from '../ui/Overlay';
import { patchEnhance } from './EnhancePanel';
import type { SkipHotRect } from './SkipButton';
import type { PlayerController } from './usePlayer';
import type { EnhanceHintFeature } from '../../types/app';
import './skip.css';

const SEEN_KEY = 'mpg-enhance-hint-seen';
const AUTO_HIDE_MS = 10_000;

function readSeen(): number {
  try {
    return Number(sessionStorage.getItem(SEEN_KEY) || 0) || 0;
  } catch {
    return 0;
  }
}

function markSeen(seq: number) {
  try {
    sessionStorage.setItem(SEEN_KEY, String(seq));
  } catch {
    /* ignore private storage errors */
  }
}

interface HintAction {
  key: string;
  label: string;
  done: string;
  run: () => void;
}

export const EnhanceHintPill: React.FC<{
  ctl: PlayerController;
  surface: 'layer' | 'overlay' | 'local';
  top?: number;
  onRect?: (r: SkipHotRect | null) => void;
  onAction?: (text: string) => void;
}> = ({ ctl, surface, top = 14, onRect, onAction }) => {
  const tr = useT();
  const hint = ctl.snap.enhanceHint;
  const [seenSeq, setSeenSeq] = useState<number>(() => readSeen());
  const [hovered, setHovered] = useState(false);
  const lastRef = useRef(hint);
  if (hint && hint.seq !== seenSeq && hint.features.length > 0) lastRef.current = hint;
  const on = Boolean(hint && hint.seq !== seenSeq && hint.features.length > 0);
  const { mounted, state } = usePresence(on, 200);
  const active = on ? hint : lastRef.current;

  const dismiss = (seq?: number) => {
    const id = seq ?? hint?.seq ?? active?.seq;
    if (!id) return;
    markSeen(id);
    setSeenSeq(id);
  };

  useEffect(() => {
    if (!on || !hint || hovered) return;
    const t = window.setTimeout(() => dismiss(hint.seq), AUTO_HIDE_MS);
    return () => window.clearTimeout(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [on, hint?.seq, hovered]);

  const ref = useRef<HTMLDivElement | null>(null);
  const onRectRef = useRef(onRect);
  onRectRef.current = onRect;

  useLayoutEffect(() => {
    if (surface !== 'layer') return;
    const report = () => {
      const e = ref.current;
      if (!on || !e) {
        onRectRef.current?.(null);
        return;
      }
      const b = e.getBoundingClientRect();
      onRectRef.current?.({
        x: Math.floor(b.left),
        y: Math.floor(b.top),
        width: Math.ceil(b.width),
        height: Math.ceil(b.height),
      });
    };
    report();
    if (!on || !ref.current) return;
    const ro = new ResizeObserver(report);
    ro.observe(ref.current);
    window.addEventListener('resize', report);
    return () => {
      ro.disconnect();
      window.removeEventListener('resize', report);
    };
  }, [surface, on, mounted, top, active?.seq]);

  useEffect(
    () => () => {
      if (surface === 'layer') onRectRef.current?.(null);
    },
    [surface],
  );

  if (!mounted || !active) return null;

  const feats = new Set<EnhanceHintFeature>(active.features);
  const actions: HintAction[] = [];
  if (feats.has('interp')) {
    actions.push({
      key: 'interp',
      label: tr('player.enhance.turnOffInterp'),
      done: tr('player.enhance.turnedOffInterp'),
      run: () => patchEnhance({ interp: '' }),
    });
  }
  if (feats.has('anime4k') || feats.has('vsr')) {
    if (feats.has('anime4k') && feats.has('vsr')) {
      actions.push({
        key: 'upscale',
        label: tr('player.enhance.turnOffUpscale'),
        done: tr('player.enhance.turnedOffUpscale'),
        run: () => patchEnhance({ anime4k: '', nvidiaVsr: false, intelVsr: false }),
      });
    } else if (feats.has('anime4k')) {
      actions.push({
        key: 'anime4k',
        label: tr('player.enhance.turnOffAnime4k'),
        done: tr('player.enhance.turnedOffAnime4k'),
        run: () => patchEnhance({ anime4k: '' }),
      });
    } else {
      actions.push({
        key: 'vsr',
        label: tr('player.enhance.turnOffUpscale'),
        done: tr('player.enhance.turnedOffUpscale'),
        run: () => patchEnhance({ nvidiaVsr: false, intelVsr: false }),
      });
    }
  } else if (feats.has('rtxhdr') && actions.length < 2) {
    actions.push({
      key: 'rtxhdr',
      label: tr('player.enhance.turnOffRtxHdr'),
      done: tr('player.enhance.turnedOffRtxHdr'),
      run: () => patchEnhance({ nvidiaHdr: false }),
    });
  }

  return (
    <div className="enhance-hint-wrap pointer-events-none absolute inset-x-0 z-[946] flex justify-center" style={{ top }}>
      <div
        ref={ref}
        className="enhance-hint-pill"
        data-state={state}
        onMouseEnter={() => setHovered(true)}
        onMouseLeave={() => setHovered(false)}
      >
        <span className="flex items-center gap-1.5 pr-1 text-[12.5px] font-medium text-white/90 whitespace-nowrap">
          <Icon name="circle-alert" size={14} color="#f5a623" still />
          {tr('player.enhance.dropHint')}
        </span>
        {actions.slice(0, 2).map((act) => (
          <button
            key={act.key}
            type="button"
            className="enhance-hint-action"
            onClick={() => {
              act.run();
              dismiss(active.seq);
              onAction?.(act.done);
            }}
          >
            {act.label}
          </button>
        ))}
        <button
          type="button"
          className="enhance-hint-close"
          aria-label={tr('common.close')}
          onClick={() => dismiss(active.seq)}
        >
          <Glyph name="x" size={12} strokeWidth={2} />
        </button>
      </div>
    </div>
  );
};
