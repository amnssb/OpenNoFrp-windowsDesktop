import { useSyncExternalStore } from 'react';
import type { LogEntry, TrafficSample } from '../types';

const MAX_LOGS = 2000;
const MAX_TRAFFIC_SAMPLES = 120;

type Listener = () => void;

let logsState: LogEntry[] = [];
let seenSeqs = new Set<number>();
let pendingLogs: LogEntry[] = [];
let flushHandle: number | null = null;
let flushUsesRaf = false;

let trafficState: TrafficSample[] = [];
let streamConnectedState = false;

const logListeners = new Set<Listener>();
const trafficListeners = new Set<Listener>();
const connectionListeners = new Set<Listener>();

function emitLogs() {
  for (const listener of logListeners) {
    listener();
  }
}

function emitTraffic() {
  for (const listener of trafficListeners) {
    listener();
  }
}

function emitConnection() {
  for (const listener of connectionListeners) {
    listener();
  }
}

function cancelPendingFlush() {
  if (flushHandle === null) return;
  if (flushUsesRaf && typeof window !== 'undefined' && window.cancelAnimationFrame) {
    window.cancelAnimationFrame(flushHandle);
  } else if (typeof window !== 'undefined') {
    window.clearTimeout(flushHandle);
  }
  flushHandle = null;
}

function flushPendingLogs() {
  flushHandle = null;
  if (pendingLogs.length === 0) return;

  const batch = pendingLogs;
  pendingLogs = [];

  const next = [...logsState];
  let changed = false;

  for (const entry of batch) {
    if (!entry) continue;
    if (entry.seq && seenSeqs.has(entry.seq)) {
      continue;
    }
    if (entry.seq) {
      seenSeqs.add(entry.seq);
    }
    next.push(entry);
    changed = true;
  }

  if (!changed) return;

  if (next.length > MAX_LOGS) {
    const trimmed = next.slice(-MAX_LOGS);
    const nextSeqs = new Set<number>();
    for (const item of trimmed) {
      if (item.seq) nextSeqs.add(item.seq);
    }
    seenSeqs = nextSeqs;
    logsState = trimmed;
  } else {
    logsState = next;
  }

  emitLogs();
}

function scheduleLogFlush() {
  if (flushHandle !== null) return;
  if (typeof window !== 'undefined' && typeof window.requestAnimationFrame === 'function') {
    flushUsesRaf = true;
    flushHandle = window.requestAnimationFrame(flushPendingLogs);
  } else if (typeof window !== 'undefined') {
    flushUsesRaf = false;
    flushHandle = window.setTimeout(flushPendingLogs, 16);
  } else {
    flushPendingLogs();
  }
}

export const liveStore = {
  setLogs(entries: LogEntry[]): void {
    cancelPendingFlush();
    pendingLogs = [];
    const deduped: LogEntry[] = [];
    const nextSeqs = new Set<number>();
    for (const entry of entries ?? []) {
      if (!entry) continue;
      if (entry.seq && nextSeqs.has(entry.seq)) continue;
      if (entry.seq) nextSeqs.add(entry.seq);
      deduped.push(entry);
    }
    const sliced = deduped.length > MAX_LOGS ? deduped.slice(-MAX_LOGS) : deduped;
    if (sliced.length !== deduped.length) {
      const trimmedSeqs = new Set<number>();
      for (const item of sliced) {
        if (item.seq) trimmedSeqs.add(item.seq);
      }
      seenSeqs = trimmedSeqs;
    } else {
      seenSeqs = nextSeqs;
    }
    logsState = sliced;
    emitLogs();
  },

  appendLog(entry: LogEntry): void {
    if (!entry) return;
    pendingLogs.push(entry);
    scheduleLogFlush();
  },

  clearLogs(): void {
    cancelPendingFlush();
    pendingLogs = [];
    seenSeqs = new Set<number>();
    if (logsState.length === 0) return;
    logsState = [];
    emitLogs();
  },

  setTrafficSamples(samples: TrafficSample[]): void {
    const list = Array.isArray(samples) ? samples : [];
    trafficState = list.length > MAX_TRAFFIC_SAMPLES ? list.slice(-MAX_TRAFFIC_SAMPLES) : [...list];
    emitTraffic();
  },

  appendTrafficSample(sample: TrafficSample): void {
    if (!sample) return;
    const next = [...trafficState, sample];
    trafficState =
      next.length > MAX_TRAFFIC_SAMPLES ? next.slice(-MAX_TRAFFIC_SAMPLES) : next;
    emitTraffic();
  },

  setStreamConnected(connected: boolean): void {
    if (streamConnectedState === connected) return;
    streamConnectedState = connected;
    emitConnection();
  },
};

function subscribeLogs(listener: Listener): () => void {
  logListeners.add(listener);
  return () => {
    logListeners.delete(listener);
  };
}

function subscribeTraffic(listener: Listener): () => void {
  trafficListeners.add(listener);
  return () => {
    trafficListeners.delete(listener);
  };
}

function subscribeConnection(listener: Listener): () => void {
  connectionListeners.add(listener);
  return () => {
    connectionListeners.delete(listener);
  };
}

export function useLogs(): LogEntry[] {
  return useSyncExternalStore(
    subscribeLogs,
    () => logsState,
    () => logsState,
  );
}

export function useTrafficSamples(): TrafficSample[] {
  return useSyncExternalStore(
    subscribeTraffic,
    () => trafficState,
    () => trafficState,
  );
}

export function useStreamConnected(): boolean {
  return useSyncExternalStore(
    subscribeConnection,
    () => streamConnectedState,
    () => streamConnectedState,
  );
}
