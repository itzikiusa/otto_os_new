// Lightweight per-tab response snapshot ring kept on the eager ResponseViewer path.
// Heavy JSON canonicalization & diff formatters stay in responseDiff.ts (lazy ResponseDiffView only).

export interface ResponseSnapshot {
  status: number;
  status_text: string;
  duration_ms: number;
  size_bytes: number;
  content_type: string | null;
  body: string;
  truncated?: boolean;
  too_large?: boolean;
  label: string;
  capturedAt: number;
}


/** Create a comparable snapshot from an API response object. */
export function snapshotFromResponse(
  r: {
    status: number;
    status_text: string;
    duration_ms: number;
    size_bytes: number;
    content_type: string | null;
    body: string;
    truncated?: boolean;
    too_large?: boolean;
  },
  label: string,
  capturedAt = Date.now(),
): ResponseSnapshot {
  return {
    status: r.status,
    status_text: r.status_text,
    duration_ms: r.duration_ms,
    size_bytes: r.size_bytes,
    content_type: r.content_type,
    body: r.body,
    truncated: r.truncated,
    too_large: r.too_large,
    label,
    capturedAt,
  };
}

export interface TabDiffState {
  latest: ResponseSnapshot | null;
  previous: ResponseSnapshot | null;
  pinned: ResponseSnapshot | null;
}

/** Bounded per-tab tracker for previous and pinned baseline responses. */
export class ResponseDiffHistory {
  private readonly map = new Map<string, TabDiffState>();
  private readonly maxTabs: number;

  constructor(maxTabs = 24) {
    this.maxTabs = maxTabs;
  }

  private ensure(tabKey: string): TabDiffState {
    let entry = this.map.get(tabKey);
    if (!entry) {
      entry = { latest: null, previous: null, pinned: null };
      this.map.set(tabKey, entry);
      if (this.map.size > this.maxTabs) {
        const oldest = this.map.keys().next().value;
        if (oldest !== undefined) this.map.delete(oldest);
      }
    }
    return entry;
  }

  /** Record a response observation for `tabKey`. If `ref` is a new response
   *  object (distinct from the previous observation), shifts prior `latest`
   *  into `previous`. Returns the updated state. */
  observe(tabKey: string, snap: ResponseSnapshot): TabDiffState {
    const st = this.ensure(tabKey);
    if (st.latest && st.latest !== snap) {
      st.previous = { ...st.latest, label: 'Previous' };
    }
    st.latest = snap;
    return st;
  }

  pin(tabKey: string, snap: ResponseSnapshot): TabDiffState {
    const st = this.ensure(tabKey);
    st.pinned = { ...snap, label: 'Pinned baseline' };
    return st;
  }

  unpin(tabKey: string): TabDiffState {
    const st = this.ensure(tabKey);
    st.pinned = null;
    return st;
  }

  get(tabKey: string): TabDiffState {
    return this.map.get(tabKey) ?? { latest: null, previous: null, pinned: null };
  }

  /** Drop tabs that are no longer open so closed tabs do not retain large bodies. */
  prune(liveTabKeys: ReadonlySet<string>): void {
    for (const k of this.map.keys()) {
      if (!liveTabKeys.has(k)) this.map.delete(k);
    }
  }
}
