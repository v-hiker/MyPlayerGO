import React, { useCallback, useMemo, useRef, useState } from 'react';
import { useApp } from '../context/AppStore';
import { useT } from '../i18n';
import { desktopBridge } from '../lib/bridge';
import { isExcludedLocalLib, isExcludedMSView, isExcludedServer, msLibKey, serverKey, toggleExcludeKey } from '../lib/homeScope';
import { cachedHome } from '../lib/msHome';
import { onForget } from '../lib/pages';
import { isMediaServerProtocol, protocolMeta, serverType } from '../lib/servers';
import type { MSHome, MSItem } from '../types/app';
import { Glyph } from './icons/Icon';
import { ServerLogo } from './ServerLogo';
import { Button, IconButton, SettingGroup, Switch } from './ui/Primitives';
import { Popover } from './ui/Overlay';

export interface LocalScopeItem {
  key: string;
  name: string;
  serverId?: string;
}

interface ScopeButtonProps {
  serverId?: string;
  homes?: MSHome[];
  localLibraries?: LocalScopeItem[];
  compact?: boolean;
}

const viewsCache = new Map<string, MSItem[]>();
onForget(() => viewsCache.clear());

function useLazyServerViews(givenHomes?: MSHome[]) {
  const { isDesktop } = useApp();
  const [, bump] = useState(0);
  const [loading, setLoading] = useState<Record<string, boolean>>({});
  const inflight = useRef<Set<string>>(new Set());

  const getViews = useCallback(
    (serverId: string): MSItem[] | undefined => {
      const given = givenHomes?.find((h) => h.serverId === serverId);
      if (given?.views.length) return given.views;
      const ch = cachedHome(serverId);
      if (ch?.views.length) return ch.views;
      return viewsCache.get(serverId);
    },
    [givenHomes],
  );

  const loadViews = useCallback(
    (serverId: string) => {
      if (!isDesktop) return;
      if (getViews(serverId) !== undefined || inflight.current.has(serverId)) return;
      inflight.current.add(serverId);
      setLoading((cur) => ({ ...cur, [serverId]: true }));
      void desktopBridge
        .msViews(serverId)
        .then((list) => {
          viewsCache.set(serverId, Array.isArray(list) ? list : []);
          bump((n) => n + 1);
        })
        .catch(() => {
          viewsCache.set(serverId, []);
          bump((n) => n + 1);
        })
        .finally(() => {
          inflight.current.delete(serverId);
          setLoading((cur) => ({ ...cur, [serverId]: false }));
        });
    },
    [isDesktop, getViews],
  );

  return { getViews, loadViews, loading };
}

function useScopeData(serverId?: string, givenLocal?: LocalScopeItem[]) {
  const { servers, media, shortcuts } = useApp();
  const scopedServers = useMemo(
    () => (serverId ? servers.filter((s) => s.id === serverId) : servers),
    [servers, serverId],
  );

  const localShortcuts = useMemo<LocalScopeItem[]>(() => {
    if (serverId) return [];
    if (givenLocal) return givenLocal.filter((l) => !l.serverId || l.serverId === 'local');
    const seen = new Map<string, LocalScopeItem>();
    for (const m of media) {
      if (m.serverId && m.serverId !== 'local') continue;
      const key = `${m.serverId}|${m.libraryPath ?? m.shortcutId ?? ''}`;
      if (!seen.has(key)) {
        const sc = m.shortcutId ? shortcuts.find((x) => x.id === m.shortcutId) : undefined;
        seen.set(key, { key, name: m.library || sc?.name || '', serverId: m.serverId });
      }
    }
    return [...seen.values()];
  }, [givenLocal, serverId, media, shortcuts]);

  return { scopedServers, localShortcuts };
}

function countExcludedViewsFor(excluded: string[], serverId: string): number {
  const prefix = `ms:${serverId}:`;
  let n = 0;
  for (const k of excluded) if (k.startsWith(prefix)) n += 1;
  return n;
}

function countRelevantExcluded(
  excluded: string[],
  serverId: string | undefined,
  scopedServers: { id: string }[],
  localShortcuts: LocalScopeItem[],
): number {
  if (!excluded.length) return 0;
  let n = 0;
  for (const s of scopedServers) {
    if (isExcludedServer(excluded, s.id)) {
      n += 1;
      continue;
    }
    n += countExcludedViewsFor(excluded, s.id);
  }
  if (!serverId) {
    for (const l of localShortcuts) {
      if (isExcludedLocalLib(excluded, l.key)) n += 1;
    }
  }
  return n;
}

const ScopeChip: React.FC<{ label: string; on: boolean; onClick: () => void }> = ({ label, on, onClick }) => (
  <button
    type="button"
    aria-pressed={on}
    onClick={onClick}
    className="ease-ui inline-flex h-[28px] max-w-full items-center gap-1 rounded-full px-2.5 text-[12px] font-medium"
    style={
      on
        ? { background: 'var(--accent-soft-strong)', color: 'var(--accent-ink)' }
        : { background: 'var(--ctl-base)', color: 'var(--ink-4)' }
    }
  >
    {on && <Glyph name="check" size={11} strokeWidth={2.5} />}
    <span className="truncate">{label}</span>
  </button>
);

const ScopeChips: React.FC<{ serverId: string; views: MSItem[]; excluded: string[]; onToggle: (key: string) => void }> = ({
  serverId,
  views,
  excluded,
  onToggle,
}) => (
  <div className="flex max-h-[180px] flex-wrap gap-1.5 overflow-y-auto">
    {views.map((v) => {
      const vk = msLibKey(serverId, v.id);
      const on = !isExcludedMSView(excluded, serverId, v.id);
      return <ScopeChip key={vk} label={v.name} on={on} onClick={() => onToggle(vk)} />;
    })}
  </div>
);

/** Popover button to toggle which servers (and optional sub-libraries) appear
 * on aggregated home pages and in playback history. Zero background requests:
 * sub-library lists are fetched lazily via MSViews only when expanded. */
export const HomeScopeButton: React.FC<ScopeButtonProps> = ({ serverId, homes: givenHomes, localLibraries, compact }) => {
  const tr = useT();
  const { settings, updateSettings } = useApp();
  const [open, setOpen] = useState(false);
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const btn = useRef<HTMLSpanElement | null>(null);
  const { scopedServers, localShortcuts } = useScopeData(serverId, localLibraries);
  const { getViews, loadViews, loading } = useLazyServerViews(givenHomes);
  const excluded = settings.homeExcludeLibs ?? [];

  const relevantCount = useMemo(
    () => countRelevantExcluded(excluded, serverId, scopedServers, localShortcuts),
    [excluded, serverId, scopedServers, localShortcuts],
  );

  const hasAny = scopedServers.length > 0 || localShortcuts.length > 0;
  if (!hasAny) return null;

  const toggleKey = (key: string) => updateSettings({ homeExcludeLibs: toggleExcludeKey(excluded, key) });
  const resetRelevant = () => {
    const next = serverId
      ? excluded.filter((k) => k !== serverKey(serverId) && !k.startsWith(`ms:${serverId}:`))
      : [];
    updateSettings({ homeExcludeLibs: next });
  };

  return (
    <>
      <span ref={btn} className="relative inline-flex shrink-0">
        {compact ? (
          <IconButton icon="sliders" label={tr('home.scope.title')} tipSide="bottom" size="sm" on={open || relevantCount > 0} onClick={() => setOpen((o) => !o)} />
        ) : (
          <Button
            size="sm"
            variant="ghost"
            icon="sliders"
            aria-expanded={open}
            style={relevantCount > 0 ? { color: 'var(--accent-ink)' } : undefined}
            onClick={() => setOpen((o) => !o)}
          >
            {relevantCount > 0 ? tr('home.scope.buttonHidden', { count: relevantCount }) : tr('home.scope.button')}
          </Button>
        )}
        {compact && relevantCount > 0 && (
          <span
            aria-hidden="true"
            className="pointer-events-none absolute top-1 right-1 h-1.5 w-1.5 rounded-full"
            style={{ background: 'var(--accent)' }}
          />
        )}
      </span>
      <Popover open={open} onClose={() => setOpen(false)} anchor={btn.current} width={320}>
        <div className="flex items-center justify-between gap-2 px-2.5 pt-1.5 pb-1">
          <span className="t-xs font-medium" style={{ color: 'var(--ink-3)' }}>
            {tr('home.scope.title')}
          </span>
          {relevantCount > 0 && (
            <button type="button" className="t-xs font-medium hover:underline" style={{ color: 'var(--accent-ink)' }} onClick={resetRelevant}>
              {tr('home.scope.showAll')}
            </button>
          )}
        </div>
        <div className="max-h-[380px] space-y-1 overflow-y-auto px-1 pb-1">
          {scopedServers.map((s) => {
            const sKey = serverKey(s.id);
            const srvOn = !isExcludedServer(excluded, s.id);
            const isMS = isMediaServerProtocol(s.protocol);
            const views = isMS ? getViews(s.id) : undefined;
            const hiddenChildren = isMS ? countExcludedViewsFor(excluded, s.id) : 0;
            const isOpen = Boolean(expanded[s.id]);
            const meta = protocolMeta(serverType(s));

            if (serverId) {
              return (
                <div key={s.id} className="space-y-1.5">
                  <label className="ease-ui flex h-10 cursor-pointer items-center gap-2.5 rounded-[10px] px-2 hover:bg-[var(--row-hover)]">
                    <span className="t-base min-w-0 flex-1 truncate font-medium">{tr('home.scope.serverHomeToggle')}</span>
                    <Switch size="sm" checked={srvOn} onChange={() => toggleKey(sKey)} ariaLabel={s.name} />
                  </label>
                  {isMS && views && views.length > 0 && (
                    <>
                      <div className="mx-2 h-px" style={{ background: 'var(--line)' }} />
                      <div className="px-2 pt-0.5 pb-1.5" style={{ opacity: srvOn ? 1 : 0.45 }}>
                        <ScopeChips serverId={s.id} views={views} excluded={excluded} onToggle={toggleKey} />
                      </div>
                    </>
                  )}
                </div>
              );
            }

            return (
              <div key={s.id} className="rounded-[10px]">
                <div className="ease-ui flex h-10 items-center gap-2 rounded-[10px] px-2 hover:bg-[var(--row-hover)]">
                  <ServerLogo protocol={serverType(s)} size={16} still />
                  <div className="min-w-0 flex-1">
                    <div className="flex items-baseline gap-1.5">
                      <span className="t-base truncate font-medium" style={{ color: srvOn ? 'var(--ink-1)' : 'var(--ink-3)' }}>
                        {s.name}
                      </span>
                      <span className="t-xs shrink-0" style={{ color: 'var(--ink-4)' }}>
                        {meta.label}
                      </span>
                    </div>
                  </div>
                  {isMS && srvOn && (
                    <button
                      type="button"
                      className="ease-ui flex h-6 shrink-0 items-center gap-1 rounded-full px-2 text-[11px] font-medium hover:bg-[var(--ctl-base)]"
                      style={{ color: hiddenChildren > 0 ? 'var(--accent-ink)' : 'var(--ink-3)' }}
                      onClick={() => {
                        const next = !isOpen;
                        setExpanded((cur) => ({ ...cur, [s.id]: next }));
                        if (next) loadViews(s.id);
                      }}
                    >
                      <span>{hiddenChildren > 0 ? tr('home.scope.librariesHidden', { count: hiddenChildren }) : tr('home.scope.libraries')}</span>
                      {loading[s.id] ? (
                        <span className="spinner" style={{ width: 10, height: 10 }} />
                      ) : (
                        <span className="flex transition-transform duration-150" style={{ transform: isOpen ? 'rotate(180deg)' : 'none' }}>
                          <Glyph name="chevron-down" size={11} />
                        </span>
                      )}
                    </button>
                  )}
                  <Switch size="sm" checked={srvOn} onChange={() => toggleKey(sKey)} ariaLabel={s.name} />
                </div>
                {isMS && srvOn && isOpen && (
                  <div className="px-2 pt-0.5 pb-1.5 pl-6">
                    {loading[s.id] && !views ? (
                      <span className="t-xs" style={{ color: 'var(--ink-4)' }}>{tr('common.checking')}</span>
                    ) : views && views.length > 0 ? (
                      <ScopeChips serverId={s.id} views={views} excluded={excluded} onToggle={toggleKey} />
                    ) : (
                      <span className="t-xs" style={{ color: 'var(--ink-4)' }}>{tr('home.scope.emptyLibraries')}</span>
                    )}
                  </div>
                )}
              </div>
            );
          })}
          {localShortcuts.length > 0 && (
            <div className={scopedServers.length > 0 ? 'px-2 pt-1.5 pb-1' : 'px-2 py-1'}>
              {scopedServers.length > 0 && (
                <div className="t-xs pb-1.5 font-medium" style={{ color: 'var(--ink-3)' }}>
                  {tr('home.scope.localGroup')}
                </div>
              )}
              <div className="flex flex-wrap gap-1.5">
                {localShortcuts.map((l) => {
                  const name = l.name || tr('common.library');
                  return <ScopeChip key={l.key} label={name} on={!isExcludedLocalLib(excluded, l.key)} onClick={() => toggleKey(l.key)} />;
                })}
              </div>
            </div>
          )}
        </div>
      </Popover>
    </>
  );
};

/** Settings section for choosing which servers and libraries show on home pages and in playback history. */
export const HomeScopeSettings: React.FC = () => {
  const tr = useT();
  const { settings, updateSettings } = useApp();
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const { scopedServers, localShortcuts } = useScopeData();
  const { getViews, loadViews, loading } = useLazyServerViews();
  const excluded = settings.homeExcludeLibs ?? [];
  const hasAny = scopedServers.length > 0 || localShortcuts.length > 0;
  if (!hasAny) return null;

  const toggleKey = (key: string) => updateSettings({ homeExcludeLibs: toggleExcludeKey(excluded, key) });

  return (
    <SettingGroup
      title={tr('settings.home.groupScope')}
      action={
        excluded.length > 0 ? (
          <Button size="sm" onClick={() => updateSettings({ homeExcludeLibs: [] })}>
            {tr('home.scope.showAll')}
          </Button>
        ) : undefined
      }
    >
      <div className="space-y-0.5 p-1.5">
        <p className="t-xs px-3 pt-1 pb-1.5" style={{ color: 'var(--ink-3)' }}>
          {tr('settings.home.scopeDesc')}
        </p>
        {scopedServers.map((s) => {
          const sKey = serverKey(s.id);
          const srvOn = !isExcludedServer(excluded, s.id);
          const isMS = isMediaServerProtocol(s.protocol);
          const views = isMS ? getViews(s.id) : undefined;
          const hiddenChildren = isMS ? countExcludedViewsFor(excluded, s.id) : 0;
          const isOpen = Boolean(expanded[s.id]);
          const meta = protocolMeta(serverType(s));
          return (
            <div key={s.id}>
              <div className="ease-ui flex h-12 items-center gap-3 rounded-[11px] px-3 hover:bg-[var(--row-hover)]" data-setting={s.name}>
                <ServerLogo protocol={serverType(s)} size={18} still />
                <span className="min-w-0 flex-1">
                  <span className="t-base block truncate font-medium" style={{ color: srvOn ? 'var(--ink-1)' : 'var(--ink-3)' }}>
                    {s.name}
                  </span>
                  <span className="t-xs block truncate" style={{ color: 'var(--ink-4)' }}>
                    {meta.label}
                  </span>
                </span>
                {isMS && srvOn && (
                  <button
                    type="button"
                    className="ease-ui flex h-7 shrink-0 items-center gap-1 rounded-full px-2.5 text-[12px] font-medium hover:bg-[var(--ctl-base)]"
                    style={{ color: hiddenChildren > 0 ? 'var(--accent-ink)' : 'var(--ink-3)' }}
                    onClick={() => {
                      const next = !isOpen;
                      setExpanded((cur) => ({ ...cur, [s.id]: next }));
                      if (next) loadViews(s.id);
                    }}
                  >
                    <span>{hiddenChildren > 0 ? tr('home.scope.librariesHidden', { count: hiddenChildren }) : tr('home.scope.libraries')}</span>
                    {loading[s.id] ? (
                      <span className="spinner" style={{ width: 11, height: 11 }} />
                    ) : (
                      <span className="flex transition-transform duration-150" style={{ transform: isOpen ? 'rotate(180deg)' : 'none' }}>
                        <Glyph name="chevron-down" size={12} />
                      </span>
                    )}
                  </button>
                )}
                <Switch checked={srvOn} onChange={() => toggleKey(sKey)} ariaLabel={s.name} />
              </div>
              {isMS && srvOn && isOpen && (
                <div className="ml-8 px-3 pt-1 pb-2.5">
                  {loading[s.id] && !views ? (
                    <span className="t-xs" style={{ color: 'var(--ink-4)' }}>{tr('common.checking')}</span>
                  ) : views && views.length > 0 ? (
                    <ScopeChips serverId={s.id} views={views} excluded={excluded} onToggle={toggleKey} />
                  ) : (
                    <span className="t-xs" style={{ color: 'var(--ink-4)' }}>{tr('home.scope.emptyLibraries')}</span>
                  )}
                </div>
              )}
            </div>
          );
        })}
        {localShortcuts.length > 0 && (
          <div className="px-3 pt-2 pb-2">
            {scopedServers.length > 0 && (
              <div className="t-xs pb-2 font-medium" style={{ color: 'var(--ink-3)' }}>
                {tr('home.scope.localGroup')}
              </div>
            )}
            <div className="flex flex-wrap gap-1.5">
              {localShortcuts.map((l) => {
                const name = l.name || tr('common.library');
                return <ScopeChip key={l.key} label={name} on={!isExcludedLocalLib(excluded, l.key)} onClick={() => toggleKey(l.key)} />;
              })}
            </div>
          </div>
        )}
      </div>
    </SettingGroup>
  );
};
