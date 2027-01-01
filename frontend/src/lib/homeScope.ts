import { useEffect, useMemo } from 'react';
import { useApp } from '../context/AppStore';
import { desktopBridge } from './bridge';
import { remoteIdOf } from './historyArt';
import { onForget } from './pages';
import type { FolderShortcut, HistoryEntry, MediaItem, MountServer } from '../types/app';

export function serverKey(serverId: string): string {
  return `srv:${serverId}`;
}

export function isExcludedServer(excluded: string[] | undefined, serverId: string): boolean {
  return Boolean(excluded?.length && serverId && excluded.includes(serverKey(serverId)));
}

export function msLibKey(serverId: string, viewId: string): string {
  return `ms:${serverId}:${viewId}`;
}

export function isExcludedMSView(excluded: string[] | undefined, serverId: string, viewId: string): boolean {
  return Boolean(excluded?.length && excluded.includes(msLibKey(serverId, viewId)));
}

export function isExcludedLocalLib(excluded: string[] | undefined, key: string): boolean {
  return Boolean(excluded?.length && excluded.includes(key));
}

export function toggleExcludeKey(excluded: string[] | undefined, key: string): string[] {
  const list = excluded ?? [];
  return list.includes(key) ? list.filter((k) => k !== key) : [...list, key];
}

/** Returns media-server IDs whose exclusion list changed between prev and next. */
export function affectedMSServers(prev: string[] | undefined, next: string[] | undefined): string[] {
  const a = new Set((prev ?? []).filter((k) => k.startsWith('ms:')));
  const b = new Set((next ?? []).filter((k) => k.startsWith('ms:')));
  const ids = new Set<string>();
  const serverOf = (k: string) => {
    const rest = k.slice(3);
    const i = rest.indexOf(':');
    return i >= 0 ? rest.slice(0, i) : '';
  };
  for (const k of a) if (!b.has(k)) ids.add(serverOf(k));
  for (const k of b) if (!a.has(k)) ids.add(serverOf(k));
  ids.delete('');
  return [...ids];
}

function normPath(p: string): string {
  return p.replace(/\\/g, '/').replace(/\/+$/, '').toLowerCase();
}

function pathMatches(entryPath: string, prefix: string): boolean {
  if (!entryPath || !prefix) return false;
  const e = normPath(entryPath);
  const p = normPath(prefix);
  if (!p) return false;
  return e === p || e.startsWith(p.endsWith('/') ? p : `${p}/`);
}

export function isHistoryExcluded(
  h: HistoryEntry,
  excluded: string[] | undefined,
  media: MediaItem[],
  servers: MountServer[],
  shortcuts: FolderShortcut[],
): boolean {
  if (!excluded || excluded.length === 0) return false;
  if (isExcludedServer(excluded, h.serverId)) return true;
  if (h.libraryId && excluded.includes(msLibKey(h.serverId, h.libraryId))) return true;
  const matched = media.find((m) => m.id === h.mediaId || m.path === h.path);
  if (matched) {
    const key = `${matched.serverId}|${matched.libraryPath ?? matched.shortcutId ?? ''}`;
    if (excluded.includes(key)) return true;
  }
  const srv = servers.find((s) => s.id === h.serverId);
  for (const k of excluded) {
    if (k.startsWith('ms:')) continue;
    const sep = k.indexOf('|');
    if (sep < 0) continue;
    const sid = k.slice(0, sep);
    const tail = k.slice(sep + 1);
    if (!tail || h.serverId !== sid) continue;
    if (pathMatches(h.path, tail)) return true;
    const sc = shortcuts.find((x) => x.id === tail);
    if (sc && pathMatches(h.path, sc.path)) return true;
    if (srv && matched?.shortcutId && matched.shortcutId === tail) return true;
  }
  return false;
}

const resolvedAttempted = new Set<string>();
onForget(() => resolvedAttempted.clear());

/** Returns playback history filtered by settings.homeExcludeLibs, lazily backfilling
 * missing LibraryID values on Emby/Jellyfin entries when any MS library is hidden. */
export function useVisibleHistory(): { visible: HistoryEntry[]; hiddenCount: number } {
  const { history, settings, media, servers, shortcuts, isDesktop } = useApp();
  const excluded = settings.homeExcludeLibs;

  const needResolve = useMemo(() => {
    if (!isDesktop || !excluded?.length) return [];
    const excludedServers = new Set(
      excluded
        .filter((k) => k.startsWith('ms:'))
        .map((k) => {
          const rest = k.slice(3);
          const i = rest.indexOf(':');
          return i >= 0 ? rest.slice(0, i) : '';
        })
        .filter(Boolean),
    );
    if (excludedServers.size === 0) return [];
    const missing: string[] = [];
    for (const h of history) {
      if (isExcludedServer(excluded, h.serverId)) continue;
      if (h.libraryId || !excludedServers.has(h.serverId)) continue;
      const srv = servers.find((s) => s.id === h.serverId);
      if (!srv || (srv.protocol !== 'Emby' && srv.protocol !== 'Jellyfin')) continue;
      const rid = remoteIdOf(h);
      if (!rid) continue;
      const key = `${h.serverId}|${rid}`;
      if (!resolvedAttempted.has(key)) missing.push(key);
    }
    return missing;
  }, [history, excluded, servers, isDesktop]);

  useEffect(() => {
    if (needResolve.length === 0) return;
    needResolve.forEach((k) => resolvedAttempted.add(k));
    void desktopBridge.resolveHistoryLibraries().catch(() => {});
  }, [needResolve]);

  return useMemo(() => {
    if (!excluded || excluded.length === 0) return { visible: history, hiddenCount: 0 };
    const visible: HistoryEntry[] = [];
    let hiddenCount = 0;
    for (const h of history) {
      if (isHistoryExcluded(h, excluded, media, servers, shortcuts)) hiddenCount += 1;
      else visible.push(h);
    }
    return { visible, hiddenCount };
  }, [history, excluded, media, servers, shortcuts]);
}
