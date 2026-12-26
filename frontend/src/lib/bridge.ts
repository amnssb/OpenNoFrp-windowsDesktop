import type {
  DataDirInfo,
  DesktopPreferences,
  EnvDiagnosticsReport,
  EventEnvelope,
  ExistingInstallation,
  LocalPortTestResult,
  LogEntry,
  OnboardParseResult,
  OverviewStatus,
  PageId,
  PanelClientSummary,
  PanelRuleMutationRequest,
  PanelTestResult,
  Profile,
  ProfileUpdateRequest,
  RuleView,
  ServiceStatus,
  TofuChallenge,
  TrafficSample,
  UpdateCheckInfo,
  VPNLeaseEntry,
  VPNPortBookmark,
  VPNStatus,
} from '../types';

type WailsAppBindings = Record<string, (...args: unknown[]) => Promise<unknown>>;

interface WailsRuntime {
  EventsOn?: (eventName: string, callback: (...data: unknown[]) => void) => () => void;
  EventsOff?: (...eventNames: string[]) => void;
  WindowMinimise?: () => void;
  WindowToggleMaximise?: () => void;
  WindowIsMaximised?: () => Promise<boolean>;
  WindowHide?: () => void;
  Quit?: () => void;
}

declare global {
  interface Window {
    go?: {
      app?: {
        App?: WailsAppBindings;
      };
    };
    runtime?: WailsRuntime;
  }
}

export function isWailsRuntime(): boolean {
  return typeof window !== 'undefined' && Boolean(window.go?.app?.App);
}

interface HttpBridgeEnvelope<T> {
  ok: boolean;
  data?: T;
  error?: string;
}

function getBridgeToken(): string {
  if (typeof window === 'undefined') return '';
  const raw = (window as unknown as { __OPENNOFRP_BRIDGE_TOKEN__?: unknown })
    .__OPENNOFRP_BRIDGE_TOKEN__;
  return typeof raw === 'string' ? raw.trim() : '';
}

async function invoke<T>(method: string, ...args: unknown[]): Promise<T> {
  if (isWailsRuntime()) {
    const wailsApp = window.go?.app?.App;
    const fn = wailsApp?.[method];
    if (typeof fn !== 'function') {
      throw new Error(`Wails binding window.go.app.App.${method} is not available`);
    }
    const res = await fn(...args);
    return res as T;
  }

  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
  };
  const token = getBridgeToken();
  if (token) {
    headers['X-OpenNoFrp-Token'] = token;
  }

  const response = await fetch(`/api/desktop/${encodeURIComponent(method)}`, {
    method: 'POST',
    headers,
    body: JSON.stringify(args.length > 0 ? { args } : {}),
  });

  const text = await response.text();
  let parsed: HttpBridgeEnvelope<T> | null = null;
  if (text) {
    try {
      parsed = JSON.parse(text) as HttpBridgeEnvelope<T>;
    } catch {
      if (!response.ok) {
        throw new Error(text || `HTTP ${response.status}`);
      }
      throw new Error(`Invalid JSON from /api/desktop/${method}`);
    }
  }

  if (!response.ok) {
    throw new Error(parsed?.error || `HTTP ${response.status} calling ${method}`);
  }
  if (parsed && parsed.ok === false) {
    throw new Error(parsed.error || `${method} failed`);
  }
  return (parsed ? parsed.data : undefined) as T;
}

export const desktopAPI = {
  GetOverview: () => invoke<OverviewStatus>('GetOverview'),
  GetRules: () => invoke<RuleView[]>('GetRules'),
  RefreshRuleDiagnostics: () => invoke<RuleView[]>('RefreshRuleDiagnostics'),
  StartTunnel: () => invoke<void>('StartTunnel'),
  StopTunnel: () => invoke<void>('StopTunnel'),
  ReconnectTunnel: () => invoke<void>('ReconnectTunnel'),
  RespondTofu: (accept: boolean) => invoke<void>('RespondTofu', accept),
  StartProfileTunnel: (profileId: string) =>
    invoke<void>('StartProfileTunnel', profileId),
  StopProfileTunnel: (profileId: string) =>
    invoke<void>('StopProfileTunnel', profileId),
  ReconnectProfileTunnel: (profileId: string) =>
    invoke<void>('ReconnectProfileTunnel', profileId),
  RespondProfileTofu: (profileId: string, accept: boolean) =>
    invoke<void>('RespondProfileTofu', profileId, accept),
  StartAllProfiles: () => invoke<void>('StartAllProfiles'),

  ListProfiles: () => invoke<Profile[]>('ListProfiles'),
  SaveProfile: (req: ProfileUpdateRequest) => invoke<Profile>('SaveProfile', req),
  DeleteProfile: (id: string) => invoke<void>('DeleteProfile', id),
  ActivateProfile: (id: string) => invoke<OverviewStatus>('ActivateProfile', id),

  GetPreferences: () => invoke<DesktopPreferences>('GetPreferences'),
  SavePreferences: (prefs: DesktopPreferences) =>
    invoke<DesktopPreferences>('SavePreferences', prefs),

  ParseOnboardInput: (raw: string) => invoke<OnboardParseResult>('ParseOnboardInput', raw),
  DetectExistingInstall: () => invoke<ExistingInstallation>('DetectExistingInstall'),
  ApplyOnboarding: (req: ProfileUpdateRequest, installService: boolean) =>
    invoke<OverviewStatus>('ApplyOnboarding', req, installService),

  GetVPNStatus: () => invoke<VPNStatus>('GetVPNStatus'),
  ImportVPNJSON: (label: string, rawJSON: string) =>
    invoke<VPNLeaseEntry>('ImportVPNJSON', label, rawJSON),
  DeleteVPNLease: (id: string) => invoke<void>('DeleteVPNLease', id),
  UpdateVPNLeaseHosts: (id: string, hosts: string[]) =>
    invoke<VPNLeaseEntry>('UpdateVPNLeaseHosts', id, hosts),
  AddVPNBookmark: (leaseID: string, bm: VPNPortBookmark) =>
    invoke<VPNLeaseEntry>('AddVPNBookmark', leaseID, bm),
  DeleteVPNBookmark: (leaseId: string, port: number) =>
    invoke<VPNStatus>('DeleteVPNBookmark', leaseId, port),
  ConnectVPN: (leaseID: string, verbose: boolean) =>
    invoke<VPNStatus>('ConnectVPN', leaseID, verbose),
  DisconnectVPN: () => invoke<VPNStatus>('DisconnectVPN'),

  GetLogs: (limit: number) => invoke<LogEntry[]>('GetLogs', limit),
  ClearLogs: () => invoke<void>('ClearLogs'),
  ExportRedactedLogs: () => invoke<string>('ExportRedactedLogs'),

  RunEnvDiagnostics: () => invoke<EnvDiagnosticsReport>('RunEnvDiagnostics'),
  TestLocalPort: (host: string, port: number) =>
    invoke<LocalPortTestResult>('TestLocalPort', host, port),
  ServiceAction: (action: string, installDir: string, dataDir: string) =>
    invoke<ServiceStatus>('ServiceAction', action, installDir, dataDir),
  OpenDataDir: () => invoke<void>('OpenDataDir'),
  GetDataDirInfo: () => invoke<DataDirInfo>('GetDataDirInfo'),
  SetCustomDataDir: (dir: string) => invoke<DataDirInfo>('SetCustomDataDir', dir),
  SelectDirectory: (title: string, defaultDir: string) =>
    invoke<string>('SelectDirectory', title, defaultDir),
  SaveTextFile: (title: string, defaultFilename: string, content: string) =>
    invoke<string>('SaveTextFile', title, defaultFilename, content),
  OpenExternalURL: (url: string) => invoke<void>('OpenExternalURL', url),

  CheckUpdate: () => invoke<UpdateCheckInfo>('CheckUpdate'),
  ApplyUpdate: () => invoke<string>('ApplyUpdate'),
  RollbackUpdate: () => invoke<void>('RollbackUpdate'),
  RestartApp: () => invoke<void>('RestartApp'),

  PanelTestConnection: (panelURL: string, token: string) =>
    invoke<PanelTestResult>('PanelTestConnection', panelURL, token),
  PanelListClients: () => invoke<PanelClientSummary[]>('PanelListClients'),
  PanelListRules: (clientID: string) => invoke<RuleView[]>('PanelListRules', clientID),
  PanelCreateRule: (req: PanelRuleMutationRequest) =>
    invoke<RuleView>('PanelCreateRule', req),
  PanelUpdateRule: (ruleID: number, req: PanelRuleMutationRequest) =>
    invoke<RuleView>('PanelUpdateRule', ruleID, req),
  PanelSetRuleEnabled: (ruleID: number, enabled: boolean) =>
    invoke<void>('PanelSetRuleEnabled', ruleID, enabled),
  PanelDeleteRule: (ruleID: number) => invoke<void>('PanelDeleteRule', ruleID),
};

export function windowMinimise(): void {
  window.runtime?.WindowMinimise?.();
}

export function windowToggleMaximise(): void {
  window.runtime?.WindowToggleMaximise?.();
}

export async function windowIsMaximised(): Promise<boolean> {
  if (window.runtime?.WindowIsMaximised) {
    try {
      return await window.runtime.WindowIsMaximised();
    } catch {
      return false;
    }
  }
  return false;
}

export function windowClose(closeToTray: boolean): void {
  if (!window.runtime) return;
  if (closeToTray && window.runtime.WindowHide) {
    window.runtime.WindowHide();
    return;
  }
  if (window.runtime.Quit) {
    window.runtime.Quit();
  } else {
    window.runtime.WindowHide?.();
  }
}

export interface DesktopEventHandlers {
  onStatus?: (status: OverviewStatus) => void;
  onRules?: (rules: RuleView[]) => void;
  onTraffic?: (sample: TrafficSample) => void;
  onLog?: (entry: LogEntry) => void;
  onVPN?: (vpn: VPNStatus) => void;
  onTofu?: (tofu: TofuChallenge) => void;
  onNavigate?: (page: PageId) => void;
  onConnectionChange?: (connected: boolean) => void;
}

function unwrapPayload<T>(raw: unknown): T {
  if (
    raw &&
    typeof raw === 'object' &&
    'payload' in raw &&
    'type' in raw
  ) {
    return (raw as EventEnvelope<T>).payload;
  }
  return raw as T;
}

export function subscribeEvents(handlers: DesktopEventHandlers): () => void {
  const dispatch = (eventType: string, raw: unknown) => {
    const payload = unwrapPayload(raw);
    switch (eventType) {
      case 'status':
      case 'opennofrp:status':
        handlers.onStatus?.(payload as OverviewStatus);
        break;
      case 'rules':
      case 'opennofrp:rules':
        handlers.onRules?.(Array.isArray(payload) ? (payload as RuleView[]) : []);
        break;
      case 'traffic':
      case 'opennofrp:traffic':
        handlers.onTraffic?.(payload as TrafficSample);
        break;
      case 'log':
      case 'opennofrp:log':
        handlers.onLog?.(payload as LogEntry);
        break;
      case 'vpn':
      case 'opennofrp:vpn':
        handlers.onVPN?.(payload as VPNStatus);
        break;
      case 'tofu':
      case 'opennofrp:tofu':
        handlers.onTofu?.(payload as TofuChallenge);
        break;
      case 'navigate':
      case 'opennofrp:navigate':
        handlers.onNavigate?.(payload as PageId);
        break;
      default:
        break;
    }
  };

  // Mode 1: Wails v2 native runtime events
  if (isWailsRuntime() && window.runtime?.EventsOn) {
    const names = [
      'opennofrp:status',
      'opennofrp:rules',
      'opennofrp:traffic',
      'opennofrp:log',
      'opennofrp:vpn',
      'opennofrp:tofu',
      'opennofrp:navigate',
    ] as const;

    const cleanups: Array<() => void> = [];
    for (const name of names) {
      const off = window.runtime.EventsOn(name, (data: unknown) => {
        dispatch(name, data);
      });
      if (typeof off === 'function') {
        cleanups.push(off);
      }
    }
    handlers.onConnectionChange?.(true);

    return () => {
      for (const off of cleanups) {
        off();
      }
    };
  }

  // Mode 2: HTTP SSE stream for dev/preview bridge
  let closed = false;
  let source: EventSource | null = null;
  let retryTimer: number | null = null;
  let attempt = 0;

  const connect = () => {
    if (closed) return;
    try {
      const token = getBridgeToken();
      const eventsUrl = token
        ? `/api/desktop/events?token=${encodeURIComponent(token)}`
        : '/api/desktop/events';
      source = new EventSource(eventsUrl);
    } catch {
      scheduleReconnect();
      return;
    }

    source.onopen = () => {
      attempt = 0;
      handlers.onConnectionChange?.(true);
    };

    const handleRawEvent = (fallbackType: string | null) => (ev: MessageEvent) => {
      if (!ev.data) return;
      try {
        const parsed = JSON.parse(ev.data) as EventEnvelope | unknown;
        if (
          parsed &&
          typeof parsed === 'object' &&
          'type' in parsed &&
          typeof (parsed as EventEnvelope).type === 'string'
        ) {
          const env = parsed as EventEnvelope;
          dispatch(env.type, env.payload);
        } else if (fallbackType) {
          dispatch(fallbackType, parsed);
        }
      } catch {
        // Ignore malformed SSE keepalive payloads
      }
    };

    source.onmessage = handleRawEvent(null);

    const namedEvents = [
      'status',
      'rules',
      'traffic',
      'log',
      'vpn',
      'tofu',
      'navigate',
      'opennofrp:status',
      'opennofrp:rules',
      'opennofrp:traffic',
      'opennofrp:log',
      'opennofrp:vpn',
      'opennofrp:tofu',
      'opennofrp:navigate',
    ];
    for (const evName of namedEvents) {
      source.addEventListener(evName, handleRawEvent(evName) as EventListener);
    }

    source.onerror = () => {
      handlers.onConnectionChange?.(false);
      source?.close();
      source = null;
      scheduleReconnect();
    };
  };

  const scheduleReconnect = () => {
    if (closed || retryTimer !== null) return;
    const delay = Math.min(8000, 1000 * Math.pow(1.6, attempt));
    attempt += 1;
    retryTimer = window.setTimeout(() => {
      retryTimer = null;
      connect();
    }, delay);
  };

  connect();

  return () => {
    closed = true;
    if (retryTimer !== null) {
      window.clearTimeout(retryTimer);
      retryTimer = null;
    }
    source?.close();
    source = null;
  };
}
