import { Head, router } from '@inertiajs/react';
import { Building2, MessageSquare, Table2, Telescope } from 'lucide-react';
import {
    motion,
    type MotionValue,
    useAnimationFrame,
    useMotionValue,
} from 'motion/react';
import { type ReactNode, useEffect, useMemo, useRef, useState } from 'react';
import { AssistantMarkdown } from '@/components/assistant-markdown';
import {
    CompanyWatchAction,
    CompanyWatchUpdates,
} from '@/components/company-watch';
import { EnrichmentComposer } from '@/components/enrichment-composer';
import { EnrichmentResultActions } from '@/components/enrichment-result-actions';
import {
    Message,
    MessageContent,
    MessageGroup,
} from '@/components/agents/message';
import {
    MessageBubble,
    MessageBubbleContent,
} from '@/components/agents/message-bubble';
import { ContextMeter } from '@/components/agents/context-meter';
import { RunActivity, RunSources } from '@/components/run-activity';
import {
    researchStage,
    type AgentEvent,
    type RunChild,
    type ToolCall,
} from '@/components/run-activity-data';
import {
    ToolApproval,
    type ToolApprovalStatus,
} from '@/components/agents/tool-approval';
import { TodoList, type TodoItem } from '@/components/agents/todo-list';
import { QuestionCard } from '@/components/question-card';
import { MessageScroller } from '@/components/agents/message-scroller';
import { PromptInput } from '@/components/agents/prompt-input';
import { VoiceOrb } from '@/components/agents/voice-orb';
import {
    Select,
    SelectContent,
    SelectItem,
    SelectTrigger,
    SelectValue,
} from '@/components/ui/select';
import { AgentAvatar } from '@/components/agent-avatar';
import { ComposerGlow } from '@/components/composer-glow';
import { SPRING_LAYOUT } from '@/lib/ease';
import { agent, agentChat, cancelRun } from '@/routes';

type RunLifecycle = {
    status: StoredRun['status'];
    background_research: boolean;
    cancel_requested: boolean;
    waiting_for?: 'capacity';
};

// The socket marks arrivals in memory. JSON snapshots leave the symbol out.
const liveReply = Symbol('liveReply');
type TurnEvent = AgentEvent & { [liveReply]?: true };

type Turn = {
    id: number;
    from: 'user' | 'assistant';
    text: string; // prompt, error, or a legacy saved reply
    messages?: string[];
    runId?: string;
    deepResearch?: boolean;
    companyResearch?: boolean;
    enrichment?: boolean;
    backgroundResearch?: boolean;
    createdAt?: string;
    finishedAt?: string;
    lifecycle?: RunLifecycle;
    cancelling?: boolean;
    retryPrompt?: string;
    events?: TurnEvent[];
    children?: RunChild[];
    latestChildId?: string;
    status?: 'queued' | 'working' | 'done' | 'error';
    restoredThrough?: number; // legacy journal entries replayed on reload
    startedAt?: number; // performance.now() when the first event arrived
    seconds?: number; // how long the run took
};

// Preserve the original tab-local chat while older sessions are still open.
const STORAGE_KEY = 'hypo.agent.turns';
const loadTurns = (): Turn[] => {
    try {
        const turns: Turn[] = JSON.parse(
            sessionStorage.getItem(STORAGE_KEY) ?? '[]',
        );
        // Reloaded before the run was started: there is nothing to reattach to.
        return turns.map((t) =>
            (t.status === 'working' || t.status === 'queued') && !t.runId
                ? {
                      ...t,
                      status: 'error',
                      text: 'The page reloaded before the run started.',
                  }
                : t.status === 'working' || t.status === 'queued'
                  ? {
                        ...t,
                        events: [],
                        messages: [],
                        startedAt: undefined,
                        restoredThrough: Math.max(
                            t.restoredThrough ?? -1,
                            t.events?.at(-1)?.seq ?? -1,
                        ),
                    }
                  : t,
        );
    } catch {
        return [];
    }
};

type StoredRun = {
    id: string;
    prompt: string;
    events: AgentEvent[];
    children?: RunChild[];
    failure: string;
    status: 'queued' | 'starting' | 'running' | 'succeeded' | 'failed';
    scheduled?: boolean;
    deep_research?: boolean;
    company_research?: boolean;
    enrichment?: boolean;
    background_research?: boolean;
    created_at?: string;
    finished_at?: string;
};

type AgentProps = {
    conversationID: string;
    runs: StoredRun[];
    newChat: boolean;
};

const restoreRuns = (runs: StoredRun[]): Turn[] =>
    runs.flatMap((run, i): Turn[] => [
        {
            id: i * 2,
            from: 'user',
            text: run.scheduled ? `Scheduled task: ${run.prompt}` : run.prompt,
        },
        {
            id: i * 2 + 1,
            from: 'assistant',
            text: run.failure,
            events: run.events,
            children: run.children,
            runId: run.id,
            deepResearch: run.deep_research,
            companyResearch: run.company_research,
            enrichment: run.enrichment,
            backgroundResearch: run.background_research,
            createdAt: run.created_at,
            finishedAt: run.finished_at,
            retryPrompt: run.scheduled ? undefined : run.prompt,
            status:
                run.status === 'succeeded'
                    ? 'done'
                    : run.status === 'failed'
                      ? 'error'
                      : run.status === 'queued' || run.status === 'starting'
                        ? 'queued'
                        : 'working',
        },
    ]);

const isBackground = (turn: Turn) =>
    turn.deepResearch ||
    turn.companyResearch ||
    turn.enrichment ||
    turn.lifecycle?.background_research ||
    turn.backgroundResearch;

type DeliveredReport = {
    id: string;
    lead: string;
    text: string;
    animate?: boolean;
    failed: boolean;
    journal: Turn;
};

const reportID = (turn: Turn) => `report-${turn.runId}`;

function placeReports(turns: Turn[]) {
    const reportsAfter = new Map<number, DeliveredReport[]>();
    const delivered = new Set<number>();
    const finished = turns
        .filter((t) => t.runId && t.finishedAt && isBackground(t))
        .sort((a, b) =>
            a.finishedAt! < b.finishedAt!
                ? -1
                : a.finishedAt! > b.finishedAt!
                  ? 1
                  : 0,
        );
    for (const turn of finished) {
        const after = turns.findLast(
            (t) =>
                t.from === 'assistant' &&
                t.createdAt &&
                t.createdAt < turn.finishedAt!,
        );
        if (!after || after.id <= turn.id) continue;

        const final = turn.events?.at(-1);
        const failed = final?.kind === 'failed' || turn.status === 'error';
        const text = failed
            ? final?.err || turn.text
            : final?.kind === 'model_reply' && !final.tool_calls?.length
              ? final.assistant_message || final.text
              : undefined;
        if (!text) continue;

        const prompt = (
            turn.retryPrompt ??
            turns.find((t) => t.id === turn.id - 1)?.text ??
            ''
        )
            .replace(/\s+/g, ' ')
            .trim();
        const excerpt =
            prompt.length > 64 ? `${prompt.slice(0, 64).trimEnd()}…` : prompt;
        const label = turn.enrichment
            ? failed
                ? 'Enrichment failed'
                : 'Enrichment finished'
            : turn.companyResearch
              ? failed
                  ? 'Company research failed'
                  : 'Company research finished'
              : failed
                ? 'Research failed'
                : 'Research finished';
        const report = {
            id: reportID(turn),
            lead: excerpt ? `${label} · ${excerpt}` : label,
            text,
            animate: final?.[liveReply],
            failed,
            journal: turn,
        };
        const group = reportsAfter.get(after.id);
        if (group) group.push(report);
        else reportsAfter.set(after.id, [report]);
        delivered.add(turn.id);
    }
    return {
        rows: turns.flatMap((turn): (Turn | DeliveredReport)[] => [
            turn,
            ...(reportsAfter.get(turn.id) ?? []),
        ]),
        delivered,
    };
}

const assistantMessages = (turn: Turn) => {
    const messages = (turn.events ?? []).flatMap((e) =>
        e.assistant_message ? [e.assistant_message] : [],
    );
    return messages.length
        ? messages
        : (turn.messages ??
              (turn.status === 'done' && turn.text ? [turn.text] : []));
};

type ChatFrame =
    | {
          type: 'accepted';
          request_id: string;
          run_id: string;
          conversation_id: string;
          created_at?: string;
      }
    | { type: 'rejected'; request_id: string; error: string }
    | { type: 'lifecycle'; run_id: string; lifecycle: RunLifecycle }
    | {
          type: 'event';
          run_id: string;
          seq: number;
          event: AgentEvent;
          finished_at?: string;
          background_research?: boolean;
      }
    | {
          type: 'child_event';
          run_id: string;
          child_id: string;
          title: string;
          seq: number;
          event: AgentEvent;
      }
    | { type: 'end'; run_id: string }
    | { type: 'error'; run_id: string; error?: string; finished_at?: string }
    | { type: 'ping' | 'pong' };

const runModes = [
    {
        value: 'chat',
        label: 'Chat',
        icon: MessageSquare,
        color: 'text-muted-foreground',
    },
    {
        value: 'research',
        label: 'Deep research',
        icon: Telescope,
        color: 'text-cyan-700 dark:text-cyan-400',
    },
    {
        value: 'company',
        label: 'Company research',
        icon: Building2,
        color: 'text-emerald-700 dark:text-emerald-400',
    },
    {
        value: 'enrichment',
        label: 'Enrichment',
        icon: Table2,
        color: 'text-violet-700 dark:text-violet-400',
    },
] as const;

type RunMode = (typeof runModes)[number]['value'];

type QueuedPrompt = {
    replyId: number;
    prompt: string;
    mode: RunMode;
    retrySource?: string;
    sentOn?: WebSocket;
    initialHistory?: { role: Turn['from']; content: string }[];
};

// The run's requests to the user (approval_requested): Write calls to
// approve, and ask_user questions. Each comes with its call, the user's
// decision once made, and the call's result once it has one.
type UserRequest = {
    seq: number;
    call: ToolCall;
    decided?: AgentEvent;
    result?: AgentEvent;
};

type TimelineItem =
    | { kind: 'message'; seq: number; text: string; animate?: boolean }
    | { kind: 'request'; seq: number; request: UserRequest }
    | { kind: 'plan'; seq: number; items: TodoItem[] }
    | { kind: 'screenshot'; seq: number; id: string };

const timeline = (turn: Turn, omitFinal = false): TimelineItem[] => {
    const items: TimelineItem[] = [];
    const calls = new Map<string, ToolCall>();
    const requests = new Map<string, UserRequest>();
    const events = turn.events ?? [];
    const final = events.at(-1);
    const omit =
        omitFinal && final?.kind === 'model_reply' && !final.tool_calls?.length;
    let latestPlan: number | undefined;
    events.forEach((event, index) => {
        const seq = event.seq ?? index;
        if (event.assistant_message && !(omit && index === events.length - 1)) {
            items.push({
                kind: 'message',
                seq,
                text: event.assistant_message,
                animate: event[liveReply],
            });
        }
        if (event.kind === 'model_reply') {
            calls.clear();
            requests.clear();
            for (const call of event.tool_calls ?? []) calls.set(call.id, call);
        }
        const id = event.call_id;
        if (!id) return;
        const call = calls.get(id);
        const request = requests.get(id);
        if (event.kind === 'approval_requested' && call) {
            const pending = { seq, call };
            requests.set(id, pending);
            items.push({ kind: 'request', seq, request: pending });
        }
        if (event.kind === 'approval_decided' && request)
            request.decided = event;
        if (event.kind !== 'tool_result') return;
        if (request) request.result = event;
        if (event.is_error) return;
        if (call?.name === 'browser_screenshot') {
            const artifact = event.text
                ?.trimEnd()
                .match(/\[artifact:(a-[A-Z2-7]+)\]$/)?.[1];
            if (artifact) items.push({ kind: 'screenshot', seq, id: artifact });
        }
        if (call?.name === 'todo_write') {
            const args = call.args as
                { todos?: { content: string; status: string }[] } | undefined;
            const todos = (args?.todos ?? []).map((todo, index): TodoItem => ({
                id: String(index),
                title: todo.content,
                status:
                    todo.status === 'in_progress'
                        ? 'in-progress'
                        : (todo.status as TodoItem['status']),
            }));
            latestPlan = seq;
            items.push({ kind: 'plan', seq, items: todos });
        }
    });
    if (!omit && !items.some((item) => item.kind === 'message')) {
        // Old tab-local chats may only have saved message strings.
        assistantMessages(turn).forEach((text, index) =>
            items.push({ kind: 'message', seq: index, text }),
        );
    }
    return items.filter(
        (item) => item.kind !== 'plan' || item.seq === latestPlan,
    );
};

const approvalStatus = ({
    decided,
    result,
}: UserRequest): ToolApprovalStatus =>
    !decided
        ? 'pending'
        : !decided.approved
          ? 'denied'
          : !result
            ? 'running'
            : result.is_error
              ? 'error'
              : 'complete';

// What the user is asked to approve, as ToolApproval parameters: the URL,
// then each form field.
const approvalParameters = (call: ToolCall) => {
    const args = (call.args ?? {}) as {
        url?: unknown;
        form?: unknown;
        fields?: Record<string, unknown>;
        kind?: unknown;
        content?: unknown;
        when?: unknown;
        timezone?: unknown;
        task?: unknown;
        repeat?: unknown;
    };
    if (call.name === 'schedule') {
        return [
            { id: 'task', label: 'Task', value: String(args.task ?? '') },
            {
                id: 'repeat',
                label: 'Repeats',
                value: String(args.repeat ?? 'once'),
            },
            { id: 'when', label: 'First run', value: String(args.when ?? '') },
            {
                id: 'timezone',
                label: 'Timezone',
                value: String(args.timezone ?? ''),
            },
        ];
    }
    if (call.name === 'remember') {
        return [
            { id: 'kind', label: 'Type', value: String(args.kind ?? '') },
            {
                id: 'content',
                label: 'Memory',
                value: String(args.content ?? ''),
            },
        ];
    }
    const params = [];
    if (typeof args.url === 'string')
        params.push({ id: 'url', label: 'Page', value: args.url });
    if (typeof args.form === 'number' && args.form > 0)
        params.push({ id: 'form', label: 'Form', value: `#${args.form}` });
    for (const [name, value] of Object.entries(args.fields ?? {}))
        params.push({ id: `field-${name}`, label: name, value: String(value) });
    return params;
};

export default function Agent(props: AgentProps) {
    const [mode, setMode] = useState<RunMode>('chat');
    return (
        <Chat
            key={props.conversationID || (props.newChat ? 'new' : 'legacy')}
            {...props}
            mode={mode}
            setMode={setMode}
        />
    );
}

const isStopping = (turn: Turn) =>
    turn.cancelling || turn.lifecycle?.cancel_requested;

function queueLabel(turn: Turn, connected: boolean) {
    if (turn.status === 'queued') {
        const background = isBackground(turn);
        if (!turn.runId)
            return connected ? 'Sending…' : 'Waiting for connection…';
        if (turn.lifecycle?.status === 'starting') return 'Starting…';
        if (turn.lifecycle?.waiting_for === 'capacity')
            return background
                ? 'Research will start when another finishes'
                : 'Waiting for a chat slot';
        return background ? 'Research will start shortly' : 'Queued';
    }
}

const elapsedSeconds = (startedAt: number) =>
    Math.round((performance.now() - startedAt) / 1000);

// ponytail: fixed window until the server exposes the active model's limit.
const CONTEXT_LIMIT = 128000;

function Chat({
    conversationID,
    runs,
    newChat,
    mode,
    setMode,
}: AgentProps & {
    mode: RunMode;
    setMode: (mode: RunMode) => void;
}) {
    const deepResearch = mode === 'research';
    const companyResearch = mode === 'company';
    const enrichment = mode === 'enrichment';
    const [legacy] = useState(
        () => !conversationID && !newChat && loadTurns().length > 0,
    );
    const [turns, setTurns] = useState<Turn[]>(() =>
        legacy ? loadTurns() : restoreRuns(runs),
    );
    const nextId = useRef(Math.max(0, ...turns.map((t) => t.id + 1)));
    const [legacyLimit] = useState(() =>
        Math.max(0, ...turns.map((t) => t.id + 1)),
    );
    const activeRuns = turns.filter(
        (t) => t.status === 'working' || t.status === 'queued',
    );
    const loading = activeRuns.length > 0;
    const latestUsage = turns
        .findLast((turn) => turn.from === 'assistant')
        ?.events?.findLast(
            (event) => event.kind === 'model_reply' && event.usage,
        )?.usage;
    // Stop ends the chat reply first; background research survives it and
    // is stopped by a later press once nothing else is running.
    const stoppable = activeRuns.filter((t) => t.runId && !isStopping(t));
    const foreground = stoppable.filter((t) => !isBackground(t));
    const stoppableRuns = foreground.length ? foreground : stoppable;
    const [promptValue, setPromptValue] = useState('');
    const composerRef = useRef<HTMLDivElement>(null);
    const chatLayout = useRef<HTMLDivElement>(null);
    const socket = useRef<WebSocket | null>(null);
    const chat = useRef(conversationID);
    const pending = useRef(new Map<string, QueuedPrompt>());
    const watches = useRef(
        new Map<string, { replyId: number; after: number; started?: number }>(),
    );
    const navigating = useRef(false);
    const [changingChat, setChangingChat] = useState(false);
    const [connected, setConnected] = useState(false);

    useEffect(() => {
        if (legacy)
            sessionStorage.setItem(
                STORAGE_KEY,
                JSON.stringify(turns.filter((turn) => turn.id < legacyLimit)),
            );
    }, [legacy, legacyLimit, turns]);

    // The orb breathes quietly at rest and pulses while the agent works.
    const activity = useMotionValue(0.06);
    useAnimationFrame((t) => {
        activity.set(loading ? 0.35 + 0.4 * Math.sin(t / 240) ** 2 : 0.06);
    });

    // Approvals the user has answered whose decision hasn't come back in the
    // stream yet, keyed run ID + call ID.
    const [deciding, setDeciding] = useState(new Set<string>());

    const decide = async (
        runId: string,
        request: UserRequest,
        approved: boolean,
        answer?: string,
    ) => {
        const callId = request.call.id;
        const key = `${runId}/${request.seq}`;
        setDeciding((d) => new Set(d).add(key));
        const res = await fetch(
            `/api/runs/${encodeURIComponent(runId)}/approvals`,
            {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ call_id: callId, approved, answer }),
            },
        ).catch(() => null);
        if (!res?.ok) {
            setDeciding((d) => {
                const next = new Set(d);
                next.delete(key);
                return next;
            });
            alert('Your answer could not be sent. Please try again.');
        }
    };

    const update = (id: number, f: (t: Turn) => Turn) =>
        setTurns((ts) => ts.map((t) => (t.id === id ? f(t) : t)));

    const stopRun = async (turn: Turn) => {
        if (!turn.runId) return;
        update(turn.id, (t) => ({ ...t, cancelling: true }));
        const request = cancelRun(turn.runId);
        const res = await fetch(request.url, { method: request.method }).catch(
            () => null,
        );
        if (res?.status !== 202) {
            update(turn.id, (t) => ({ ...t, cancelling: false }));
            alert('The stop request could not be sent. Please try again.');
        }
    };

    const sendPending = (ws: WebSocket) => {
        if (ws.readyState !== WebSocket.OPEN) return;
        for (const [requestId, task] of pending.current) {
            if (task.sentOn !== ws) {
                ws.send(
                    JSON.stringify({
                        type: 'submit',
                        request_id: requestId,
                        conversation_id: chat.current,
                        prompt: task.prompt,
                        deep_research: task.mode === 'research',
                        company_research: task.mode === 'company',
                        enrichment: task.mode === 'enrichment',
                        enrichment_retry: task.retrySource,
                        initial_history: chat.current
                            ? undefined
                            : task.initialHistory,
                    }),
                );
                task.sentOn = ws;
            }
            // The first acknowledgement gives every subsequent task the
            // same saved conversation, including tasks entered while it is created.
            if (!chat.current) break;
        }
    };

    useEffect(() => {
        let closed = false;
        let timer: ReturnType<typeof setTimeout>;
        let heartbeat: ReturnType<typeof setInterval>;
        let delay = 500;
        let lastFrame = 0;
        const anchor = window.location.hash.slice(1);
        if (anchor) document.getElementById(anchor)?.scrollIntoView();
        const subscriptions = watches.current;
        for (const turn of turns) {
            if (
                turn.runId &&
                (turn.status === 'working' || turn.status === 'queued')
            ) {
                watches.current.set(turn.runId, {
                    replyId: turn.id,
                    after: turn.events?.at(-1)?.seq ?? -1,
                });
            }
        }

        const connect = () => {
            const url = new URL('/api/chat/socket', window.location.href);
            url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
            const ws = new WebSocket(url);
            socket.current = ws;
            const watch = (runId: string, after: number) =>
                ws.send(
                    JSON.stringify({ type: 'watch', run_id: runId, after }),
                );
            ws.onopen = () => {
                if (closed) return;
                setConnected(true);
                lastFrame = Date.now();
                delay = 500;
                for (const [runId, subscription] of watches.current)
                    watch(runId, subscription.after);
                sendPending(ws);
                heartbeat = setInterval(() => {
                    if (Date.now() - lastFrame > 45000) ws.close();
                    else if (ws.readyState === WebSocket.OPEN)
                        ws.send(JSON.stringify({ type: 'ping' }));
                }, 15000);
            };
            ws.onmessage = (message) => {
                if (closed) return;
                lastFrame = Date.now();
                const frame = JSON.parse(message.data) as ChatFrame;
                if (frame.type === 'accepted' || frame.type === 'rejected') {
                    const task = pending.current.get(frame.request_id);
                    if (!task) return;
                    pending.current.delete(frame.request_id);
                    if (frame.type === 'accepted') {
                        chat.current = frame.conversation_id;
                        update(task.replyId, (t) => ({
                            ...t,
                            runId: frame.run_id,
                            createdAt: frame.created_at,
                        }));
                        watches.current.set(frame.run_id, {
                            replyId: task.replyId,
                            after: -1,
                        });
                        watch(frame.run_id, -1);
                    } else {
                        update(task.replyId, (t) => ({
                            ...t,
                            status: 'error',
                            text: frame.error,
                        }));
                    }
                    sendPending(ws);
                    if (
                        !conversationID &&
                        chat.current &&
                        pending.current.size === 0 &&
                        !navigating.current
                    ) {
                        navigating.current = true;
                        setChangingChat(true);
                        router.visit(agentChat(chat.current), {
                            replace: true,
                            preserveState: true,
                            onFinish: () => {
                                navigating.current = false;
                                setChangingChat(false);
                            },
                        });
                    }
                    return;
                }
                if (!('run_id' in frame)) return;
                const subscription = watches.current.get(frame.run_id);
                if (!subscription) return;
                if (frame.type === 'lifecycle') {
                    update(subscription.replyId, (t) => ({
                        ...t,
                        lifecycle: frame.lifecycle,
                        cancelling:
                            frame.lifecycle.cancel_requested || t.cancelling,
                        status:
                            frame.lifecycle.status === 'running'
                                ? 'working'
                                : t.status,
                    }));
                } else if (frame.type === 'child_event') {
                    update(subscription.replyId, (turn) => {
                        const children = turn.children ?? [];
                        const child = children.find(
                            ({ id }) => id === frame.child_id,
                        );
                        if ((child?.events.at(-1)?.seq ?? -1) >= frame.seq)
                            return turn;
                        const event = { ...frame.event, seq: frame.seq };
                        const stageCall = turn.events?.findLast(
                            (entry) => entry.kind === 'model_reply',
                        )?.tool_calls?.[0];
                        const stage =
                            stageCall && researchStage(stageCall.name);
                        const nextChild = child
                            ? { ...child, events: [...child.events, event] }
                            : {
                                  id: frame.child_id,
                                  title: frame.title,
                                  stage,
                                  events: [event],
                              };
                        return {
                            ...turn,
                            latestChildId: frame.child_id,
                            children: child
                                ? children.map((entry) =>
                                      entry === child ? nextChild : entry,
                                  )
                                : [...children, nextChild],
                        };
                    });
                } else if (frame.type === 'event') {
                    if (frame.seq <= subscription.after) return;
                    subscription.after = frame.seq;
                    const startedAt = (subscription.started ??=
                        performance.now());
                    const e = { ...frame.event, seq: frame.seq };
                    update(subscription.replyId, (t) => ({
                        ...t,
                        status: 'working',
                        startedAt,
                        events: [
                            ...(t.events ?? []),
                            {
                                ...e,
                                [liveReply]:
                                    frame.seq > (t.restoredThrough ?? -1)
                                        ? true
                                        : undefined,
                            },
                        ],
                        finishedAt: frame.finished_at,
                        backgroundResearch:
                            frame.background_research || t.backgroundResearch,
                        text:
                            e.kind === 'failed'
                                ? `The run stopped: ${e.err}`
                                : t.text,
                    }));
                } else if (frame.type === 'end' || frame.type === 'error') {
                    watches.current.delete(frame.run_id);
                    const seconds =
                        subscription.started === undefined
                            ? 0
                            : elapsedSeconds(subscription.started);
                    update(subscription.replyId, (t) => ({
                        ...t,
                        status:
                            frame.type === 'error' ||
                            t.events?.at(-1)?.kind === 'failed'
                                ? 'error'
                                : 'done',
                        text:
                            frame.type === 'error'
                                ? frame.error ||
                                  'The run stopped before it finished.'
                                : t.text,
                        seconds,
                        cancelling: false,
                        finishedAt:
                            frame.type === 'error'
                                ? frame.finished_at
                                : t.finishedAt,
                    }));
                }
            };
            ws.onclose = () => {
                clearInterval(heartbeat);
                if (closed) return;
                setConnected(false);
                timer = setTimeout(connect, delay);
                delay = Math.min(delay * 2, 8000);
            };
        };
        connect();
        return () => {
            closed = true;
            clearTimeout(timer);
            clearInterval(heartbeat);
            socket.current?.close();
            socket.current = null;
            for (const subscription of subscriptions.values())
                subscription.after = -1;
        };
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, []);

    const submit = (prompt: string, runMode = mode, retrySource?: string) => {
        const text = runMode === 'enrichment' ? prompt : prompt.trim();
        if (!text.trim() || navigating.current) return false;
        const userId = nextId.current++;
        const replyId = nextId.current++;
        const initialHistory =
            legacy && !chat.current && runMode !== 'company'
                ? turns
                      .filter((turn) => turn.id < legacyLimit)
                      .flatMap((turn) =>
                          (turn.from === 'user'
                              ? [turn.text]
                              : turn.status === 'done'
                                ? assistantMessages(turn)
                                : []
                          )
                              .filter((content) => content.trim())
                              .map((content) => ({ role: turn.from, content })),
                      )
                      .slice(-99)
                : undefined;
        pending.current.set(crypto.randomUUID(), {
            replyId,
            prompt: text,
            mode: runMode,
            retrySource,
            initialHistory,
        });

        setTurns((t) => [
            ...t,
            { id: userId, from: 'user', text },
            {
                id: replyId,
                from: 'assistant',
                text: '',
                status: 'queued',
                retryPrompt: text,
                deepResearch: runMode === 'research',
                companyResearch: runMode === 'company',
                enrichment: runMode === 'enrichment',
            },
        ]);
        if (socket.current) sendPending(socket.current);
        return true;
    };

    const reportActions = (turn: Turn) => {
        const { runId, retryPrompt } = turn;
        if (!runId || turn.status !== 'done') return null;
        if (turn.companyResearch)
            return <CompanyWatchAction runId={runId} subject={retryPrompt} />;
        if (!turn.enrichment) return null;
        return (
            <EnrichmentResultActions
                key={runId}
                runId={runId}
                onRetry={
                    retryPrompt
                        ? () => submit(retryPrompt, 'enrichment', runId)
                        : undefined
                }
            />
        );
    };

    const renderRequest = (turn: Turn, req: UserRequest) => {
        const { call, decided } = req;
        const key = `${turn.runId}/${req.seq}`;
        const sending = !decided && deciding.has(key);
        const ended = turn.status === 'done' || turn.status === 'error';
        if (call.name === 'ask_user') {
            const a = (call.args ?? {}) as {
                question?: string;
                options?: string[];
            };
            return (
                <QuestionCard
                    key={key}
                    question={a.question ?? ''}
                    options={a.options}
                    status={
                        !decided
                            ? ended
                                ? 'skipped'
                                : sending
                                  ? 'sending'
                                  : 'pending'
                            : decided.approved
                              ? 'answered'
                              : 'skipped'
                    }
                    answer={
                        decided?.text ??
                        (ended
                            ? 'the run ended before an answer was recorded'
                            : undefined)
                    }
                    onAnswer={(answer) =>
                        decide(turn.runId!, req, true, answer)
                    }
                    onSkip={() => decide(turn.runId!, req, false)}
                />
            );
        }
        const status = approvalStatus(req);
        return (
            <ToolApproval
                key={key}
                tool={call.name}
                description={
                    call.name === 'remember'
                        ? 'Save this information for future chats.'
                        : call.name === 'schedule'
                          ? 'Run this task on the approved schedule and deliver results in this chat.'
                          : 'Allow the agent to perform this action.'
                }
                parameters={approvalParameters(call)}
                defaultOpen
                status={
                    ended && (status === 'pending' || status === 'running')
                        ? 'error'
                        : status === 'pending' && sending
                          ? 'approving'
                          : status
                }
                onApprove={() => decide(turn.runId!, req, true)}
                onDeny={() => decide(turn.runId!, req, false)}
            />
        );
    };

    const started = turns.length > 0;
    const { rows, delivered } = useMemo(() => placeReports(turns), [turns]);
    // The newest reply carries the live orb; the rest get a still one.
    const liveRow = rows.findLast(
        (row) => 'lead' in row || row.from === 'assistant',
    );

    useEffect(() => {
        const composer = composerRef.current;
        const layout = chatLayout.current;
        if (!composer || !layout) return;

        const update = () => {
            layout.style.setProperty(
                '--composer-clearance',
                `${Math.max(176, composer.offsetHeight + 32)}px`,
            );
        };
        const observer = new ResizeObserver(update);
        observer.observe(composer);
        update();
        return () => observer.disconnect();
    }, []);

    const modePicker = (
        <Select
            value={mode}
            disabled={changingChat}
            onValueChange={(value) => {
                const option = runModes.find((item) => item.value === value);
                if (!option) return;
                setMode(option.value);
                if (enrichment !== (option.value === 'enrichment')) {
                    requestAnimationFrame(() => {
                        composerRef.current
                            ?.querySelector<HTMLButtonElement>(
                                '[aria-label="Response mode"]',
                            )
                            ?.focus({ preventScroll: true });
                    });
                }
            }}
        >
            <SelectTrigger
                aria-label="Response mode"
                size="sm"
                className="rounded-full border-transparent px-2.5 text-xs font-medium shadow-none hover:bg-muted dark:bg-transparent dark:hover:bg-muted"
            >
                <SelectValue />
            </SelectTrigger>
            <SelectContent
                side="top"
                align="start"
                sideOffset={8}
                avoidCollisions
                className="min-w-40 rounded-xl motion-reduce:animate-none"
            >
                {runModes.map(({ value, label, icon: Icon, color }) => (
                    <SelectItem key={value} value={value} textValue={label}>
                        <Icon aria-hidden className={`size-3.5 ${color}`} />
                        {label}
                    </SelectItem>
                ))}
            </SelectContent>
        </Select>
    );

    return (
        <>
            <Head title="Agent" />
            <div
                ref={chatLayout}
                className="@container relative flex h-full w-full flex-col px-3 pb-4 sm:px-4"
            >
                {started ? (
                    <>
                        <MessageScroller
                            navigation="rail"
                            busy={loading}
                            className="min-h-0 flex-1"
                            viewportClassName="scroll-pb-[var(--composer-clearance,11rem)] px-1 pt-4 pb-[var(--composer-clearance,11rem)] @min-[64rem]:pr-1!"
                            contentClassName="chat-column @container min-h-full"
                        >
                            <MessageGroup spacing="default">
                                {rows.map((turn) =>
                                    'lead' in turn ? (
                                        <AssistantRow
                                            key={turn.id}
                                            live={turn === liveRow}
                                            activity={activity}
                                        >
                                            <Message
                                                id={turn.id}
                                                from="assistant"
                                                tabIndex={-1}
                                            >
                                                <div className="w-full min-w-0">
                                                    <p className="truncate text-sm text-muted-foreground">
                                                        {turn.lead}
                                                    </p>
                                                    {turn.failed ? (
                                                        <p
                                                            role="alert"
                                                            className="text-sm text-destructive"
                                                        >
                                                            {turn.text}
                                                        </p>
                                                    ) : (
                                                        <>
                                                            <AssistantMarkdown
                                                                text={turn.text}
                                                                animate={
                                                                    turn.animate
                                                                }
                                                            />
                                                            <RunSources
                                                                turn={
                                                                    turn.journal
                                                                }
                                                            />
                                                            {reportActions(
                                                                turn.journal,
                                                            )}
                                                        </>
                                                    )}
                                                </div>
                                            </Message>
                                        </AssistantRow>
                                    ) : turn.from === 'user' ? (
                                        <Message
                                            key={turn.id}
                                            from="user"
                                            className="chat-user"
                                            animateIn
                                        >
                                            <MessageBubble variant="solid">
                                                <MessageBubbleContent className="max-w-[min(82%,46rem)] wrap-anywhere">
                                                    {turn.text}
                                                </MessageBubbleContent>
                                            </MessageBubble>
                                        </Message>
                                    ) : (
                                        <AssistantRow
                                            key={turn.id}
                                            id={turn.runId}
                                            live={turn === liveRow}
                                            activity={activity}
                                        >
                                            {timeline(
                                                turn,
                                                delivered.has(turn.id),
                                            ).map((item) => (
                                                <Message
                                                    key={`${item.kind}/${item.seq}`}
                                                    from="assistant"
                                                    animateIn={
                                                        item.kind !== 'message'
                                                    }
                                                >
                                                    {item.kind === 'message' ? (
                                                        <div className="w-full min-w-0">
                                                            <AssistantMarkdown
                                                                text={item.text}
                                                                animate={
                                                                    item.animate
                                                                }
                                                            />
                                                            {turn.status ===
                                                                'done' &&
                                                                item.seq ===
                                                                    turn.events?.at(
                                                                        -1,
                                                                    )?.seq && (
                                                                    <RunSources
                                                                        turn={
                                                                            turn
                                                                        }
                                                                    />
                                                                )}
                                                            {item.seq ===
                                                                turn.events?.at(
                                                                    -1,
                                                                )?.seq &&
                                                                reportActions(
                                                                    turn,
                                                                )}
                                                        </div>
                                                    ) : (
                                                        <MessageContent>
                                                            {item.kind ===
                                                                'request' &&
                                                                renderRequest(
                                                                    turn,
                                                                    item.request,
                                                                )}
                                                            {item.kind ===
                                                                'plan' && (
                                                                <TodoList
                                                                    items={
                                                                        turn.status ===
                                                                            'done' ||
                                                                        turn.status ===
                                                                            'error'
                                                                            ? // An ended run can't progress its plan: no spinners.
                                                                              item.items.map(
                                                                                  (
                                                                                      todo,
                                                                                  ) =>
                                                                                      todo.status ===
                                                                                      'in-progress'
                                                                                          ? {
                                                                                                ...todo,
                                                                                                status: 'pending' as const,
                                                                                            }
                                                                                          : todo,
                                                                              )
                                                                            : item.items
                                                                    }
                                                                    title="Plan"
                                                                    defaultOpen={
                                                                        turn.status !==
                                                                            'done' &&
                                                                        turn.status !==
                                                                            'error'
                                                                    }
                                                                />
                                                            )}
                                                            {item.kind ===
                                                                'screenshot' && (
                                                                <a
                                                                    href={`/api/runs/${encodeURIComponent(turn.runId!)}/artifacts/${item.id}`}
                                                                    target="_blank"
                                                                    rel="noreferrer"
                                                                >
                                                                    <img
                                                                        src={`/api/runs/${encodeURIComponent(turn.runId!)}/artifacts/${item.id}`}
                                                                        alt="Screenshot of the page the agent was on"
                                                                        className="max-h-96 rounded-lg border"
                                                                        loading="lazy"
                                                                    />
                                                                </a>
                                                            )}
                                                        </MessageContent>
                                                    )}
                                                </Message>
                                            ))}
                                            {turn.events?.length ||
                                            turn.children?.length ||
                                            turn.deepResearch ||
                                            turn.companyResearch ||
                                            turn.status !== 'done' ? (
                                                <RunActivity
                                                    turn={turn}
                                                    statusLabel={
                                                        isStopping(turn)
                                                            ? 'Stopping…'
                                                            : queueLabel(
                                                                  turn,
                                                                  connected,
                                                              )
                                                    }
                                                />
                                            ) : null}
                                            {delivered.has(turn.id) ? (
                                                <a
                                                    href={`#${reportID(turn)}`}
                                                    className="text-sm text-muted-foreground underline"
                                                >
                                                    Report posted below
                                                </a>
                                            ) : (
                                                turn.status === 'error' && (
                                                    <p
                                                        role="alert"
                                                        className="text-sm text-destructive"
                                                    >
                                                        {turn.text}
                                                    </p>
                                                )
                                            )}
                                            {turn.status === 'error' &&
                                                turn.retryPrompt && (
                                                    <button
                                                        type="button"
                                                        className="text-sm text-muted-foreground underline-offset-4 hover:underline"
                                                        onClick={() =>
                                                            submit(
                                                                turn.retryPrompt!,
                                                                turn.enrichment
                                                                    ? 'enrichment'
                                                                    : turn.companyResearch
                                                                      ? 'company'
                                                                      : turn.deepResearch
                                                                        ? 'research'
                                                                        : 'chat',
                                                            )
                                                        }
                                                    >
                                                        Run again
                                                    </button>
                                                )}
                                        </AssistantRow>
                                    ),
                                )}
                                {turns.some(
                                    (turn) =>
                                        turn.companyResearch &&
                                        turn.status === 'done',
                                ) && (
                                    <CompanyWatchUpdates
                                        chat={conversationID}
                                    />
                                )}
                            </MessageGroup>
                        </MessageScroller>
                    </>
                ) : (
                    <div className="chat-column flex min-h-0 flex-1 flex-col items-center justify-center gap-6 overflow-hidden text-center">
                        <motion.div
                            layoutId="agent-orb"
                            className={enrichment ? 'max-sm:hidden' : undefined}
                            transition={SPRING_LAYOUT}
                        >
                            <VoiceOrb
                                activity={activity}
                                className="w-48 sm:w-56"
                                aria-label="Agent activity"
                            />
                        </motion.div>
                        <div className="space-y-1">
                            <h1 className="text-2xl font-semibold tracking-tight">
                                What should we investigate?
                            </h1>
                            <p className="text-sm text-muted-foreground">
                                State a hypothesis and the agent will research
                                and test it.
                            </p>
                        </div>
                    </div>
                )}
                <ComposerGlow
                    ref={composerRef}
                    active={loading}
                    className={`mx-auto transition-[max-width] duration-300 motion-reduce:transition-none ${enrichment ? 'max-w-5xl' : 'max-w-2xl'} ${started ? 'absolute inset-x-3 bottom-4 z-10 sm:inset-x-4' : 'mt-2 w-full shrink-0'}`}
                >
                    {started && !connected && (
                        <p
                            role="status"
                            className="mb-1.5 px-2 text-xs text-muted-foreground"
                        >
                            Reconnecting…
                        </p>
                    )}
                    <EnrichmentComposer
                        active={enrichment}
                        disabled={changingChat}
                        modePicker={enrichment ? modePicker : null}
                    />
                    {!enrichment && (
                        <PromptInput
                            className="border-0 bg-card/95 shadow-[0_8px_28px_rgb(0_0_0_/_0.22)] ring-1 ring-foreground/8 backdrop-blur-2xl ring-inset dark:bg-neutral-900/95 [&_button:focus-visible]:outline-2 [&_button:focus-visible]:outline-ring [&_textarea::placeholder]:text-muted-foreground"
                            disabled={changingChat}
                            value={promptValue}
                            onValueChange={setPromptValue}
                            loading={
                                !promptValue.trim() && stoppableRuns.length > 0
                            }
                            labels={{ stop: 'Stop' }}
                            onStop={() => {
                                for (const turn of stoppableRuns)
                                    void stopRun(turn);
                            }}
                            onSubmit={(prompt) => {
                                if (submit(prompt)) {
                                    setPromptValue('');
                                    setMode('chat');
                                }
                            }}
                            leadingAction={
                                <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1">
                                    {modePicker}
                                    {latestUsage && (
                                        <ContextMeter
                                            limit={CONTEXT_LIMIT}
                                            segments={[
                                                {
                                                    key: 'conversation',
                                                    label: 'Conversation',
                                                    tokens:
                                                        latestUsage.prompt_tokens +
                                                        latestUsage.completion_tokens,
                                                },
                                            ]}
                                            labels={{
                                                warning:
                                                    'Nearing the context limit.',
                                                danger: 'The context window is almost full.',
                                            }}
                                        />
                                    )}
                                </div>
                            }
                            placeholder={
                                companyResearch
                                    ? 'Enter a company name or website…'
                                    : deepResearch
                                      ? 'What should we research in depth?'
                                      : 'Describe a hypothesis to research…'
                            }
                        />
                    )}
                </ComposerGlow>
            </div>
        </>
    );
}

Agent.layout = {
    breadcrumbs: [{ title: 'Agent', href: agent() }],
};

function AssistantRow({
    live,
    activity,
    id,
    children,
}: {
    live: boolean;
    activity: MotionValue<number>;
    id?: string;
    children: ReactNode;
}) {
    return (
        <div id={id} className="assistant-row flex w-full min-w-0 gap-3">
            <AgentAvatar live={live} activity={activity} />
            <div className="flex min-w-0 flex-1 flex-col items-start gap-2">
                {children}
            </div>
        </div>
    );
}
