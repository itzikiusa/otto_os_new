import type { EmbeddedOrigin, EmbeddedThreadSource, RuntimeAccessMode, RuntimeProviderOrSlug, RuntimeSession } from '../../../lib/api/types';

export interface RuntimeStartRequest {
  provider: RuntimeProviderOrSlug;
  accountId?: string;
  cwd: string | null;
  title: string;
  /** `title` is a placeholder the agent's own name for it replaces. */
  titleAuto?: boolean;
  model: string | null;
  effort?: string;
  /** The opening turn in plan mode (where the agent has one). */
  plan?: boolean;
  prompt: string;
  /** Images / PDFs for the first message. */
  attachments?: readonly { name: string; mime: string; data_base64: string }[];
  /** The thread's access mode from the first turn on. Left out, a new
   *  thread starts in the daemon's default — Full access while Settings ›
   *  Providers skips permission prompts (the same rule terminal sessions
   *  follow), else Approval required. Embeds always name one. */
  accessMode?: RuntimeAccessMode;
  /** An embedded thread's tag and what it is about (`meta.source` /
   *  `meta.origin`, docs/features/threads-structured-runtime.md). */
  source?: EmbeddedThreadSource;
  origin?: EmbeddedOrigin;
}

export async function createRuntimeStart(req: RuntimeStartRequest, post: (body: Record<string, unknown>) => Promise<RuntimeSession>): Promise<RuntimeSession> {
  const body = {
    provider: req.provider,
    ...(req.accountId ? { account_id: req.accountId } : {}),
    cwd: req.cwd,
    title: req.title,
    ...(req.titleAuto ? { title_auto: true } : {}),
    model: req.model,
    ...(req.accessMode ? { access_mode: req.accessMode } : {}),
  };
  // The thread keeps its effort for later turns (the first prompt still
  // names it), and an embed its tag.
  const full = {
    ...body,
    ...(req.effort ? { effort: req.effort } : {}),
    ...(req.source ? { source: req.source, ...(req.origin ? { origin: req.origin } : {}) } : {}),
  };
  try {
    return await post(full);
  } catch (e) {
    // An older daemon refuses the newer fields (400 / 422): a plain thread
    // still works — the host remembers its id, the prompt carries the effort.
    const status = (e as { status?: unknown } | null)?.status;
    const extra = !!req.source || !!req.effort;
    const message = String((e as Error)?.message ?? '');
    const refused = extra && (status === 400 || status === 422)
      && !/\baccount_id\b/i.test(message) && /source|origin|effort|unknown field/i.test(message);
    if (!refused) throw e;
    return post(body);
  }
}
