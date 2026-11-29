import { Head, router } from '@inertiajs/react';
import { Telescope } from 'lucide-react';
import { motion, useAnimationFrame, useMotionValue } from 'motion/react';
import { useEffect, useMemo, useRef, useState } from 'react';
import Markdown from 'react-markdown';
import remarkGfm from 'remark-gfm';
import {
    Message,
    MessageContent,
    MessageGroup,
} from '@/components/agents/message';
import {
    MessageBubble,
    MessageBubbleContent,
} from '@/components/agents/message-bubble';
import {
    AgentActivity,
    type AgentActivityStep,
} from '@/components/agents/agent-activity';
import {
    ToolApproval,
    type ToolApprovalStatus,
} from '@/components/agents/tool-approval';
import { TodoList, type TodoItem } from '@/components/agents/todo-list';
import { QuestionCard } from '@/components/question-card';
import { GlowFrame } from '@/components/agents/glow-frame';
import { MessageScroller } from '@/components/agents/message-scroller';
import { PromptInput } from '@/components/agents/prompt-input';
import { VoiceOrb } from '@/components/agents/voice-orb';
import { SPRING_LAYOUT } from '@/lib/ease';
import { agent, agentChat, cancelRun } from '@/routes';

type ToolCall = { id: string; name: string; args?: unknown };

const host = (url: string) => {
    try {
        return new URL(url).host;
    } catch {
        return url; // not a URL: show it as given
    }
};

// A step label for a tool call, from its arguments when we know the tool:
// [while running, once done].
const toolLabel = (call: ToolCall, done: boolean) => {
    const a = (call.args ?? {}) as {
        query?: string;
        url?: string;
        element_index?: number;
        text?: string;
        option?: string;
        key?: string;
        direction?: string;
        tasks?: { title?: string }[];
    };
    const el = `element ${a.element_index ?? '?'}`;
    const labels: Record<string, [string, string]> = {
        deep_research_plan: ['Planning the research', 'Planned the research'],
        deep_research_collect: [
            'Searching for sources',
            'Collected initial evidence',
        ],
        deep_research_investigate: [
            'Investigating findings and gaps',
            'Investigated findings and gaps',
        ],
        deep_research_draft: ['Drafting the report', 'Drafted the report'],
        deep_research_review: [
            'Reviewing citations and conclusions',
            'Reviewed citations and conclusions',
        ],
        deep_research_report: ['Finalizing the report', 'Finalized the report'],
        web_search: [`Searching “${a.query}”`, `Searched “${a.query}”`],
        browse: [`Reading ${host(a.url ?? '')}`, `Read ${host(a.url ?? '')}`],
        browser_open: [
            `Opening ${host(a.url ?? '')}`,
            `Opened ${host(a.url ?? '')}`,
        ],
        browser_snapshot: ['Looking at the page', 'Looked at the page'],
        browser_click: [`Clicking ${el}`, `Clicked ${el}`],
        browser_type: [`Typing “${a.text}”`, `Typed “${a.text}”`],
        browser_select: [`Choosing “${a.option}”`, `Chose “${a.option}”`],
        browser_press: [`Pressing ${a.key}`, `Pressed ${a.key}`],
        browser_scroll: [`Scrolling ${a.direction}`, `Scrolled ${a.direction}`],
        browser_back: ['Going back', 'Went back'],
        browser_wait: [`Waiting for “${a.text}”`, `Waited for “${a.text}”`],
        browser_screenshot: ['Taking a screenshot', 'Took a screenshot'],
        todo_write: ['Updating the plan', 'Updated the plan'],
        search_tools: ['Looking up tools', 'Looked up tools'],
        ask_user: ['Asking you', 'Asked you'],
        read_skill: ['Loading a skill', 'Loaded a skill'],
        schedule: ['Scheduling a task', 'Scheduled a task'],
        remember: ['Saving a memory', 'Saved a memory'],
        recall: ['Searching saved memories', 'Searched saved memories'],
        session_search: ['Searching past chats', 'Searched past chats'],
        research: [
            `Researching ${a.tasks?.length ?? ''} topics`,
            `Researched ${(a.tasks ?? []).map((t) => t.title).join(', ')}`,
        ],
    };
    const [running, finished] = labels[call.name] ?? [
        `Running ${call.name}`,
        `Ran ${call.name}`,
    ];
    return done ? finished : running;
};

// One agent.Event from the run's stream (internal/agent/events.go).
type AgentEvent = {
    kind:
        | 'user_message'
        | 'model_reply'
        | 'tool_result'
        | 'failed'
        | 'approval_requested'
        | 'approval_decided';
    text?: string;
    assistant_message?: string;
    seq?: number;
    tool_calls?: ToolCall[];
    call_id?: string;
    is_error?: boolean;
    approved?: boolean;
    err?: string;
};

type RunLifecycle = {
    status: StoredRun['status'];
    background_research: boolean;
    cancel_requested: boolean;
    waiting_for?: 'capacity';
};

type Turn = {
    id: number;
    from: 'user' | 'assistant';
    text: string; // prompt, error, or a legacy saved reply
    messages?: string[];
    runId?: string;
    deepResearch?: boolean;
    backgroundResearch?: boolean;
    createdAt?: string;
    finishedAt?: string;
    lifecycle?: RunLifecycle;
    cancelling?: boolean;
    retryPrompt?: string;
    events?: AgentEvent[];
    status?: 'queued' | 'working' | 'done' | 'error';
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
                  ? { ...t, events: [], messages: [], startedAt: undefined }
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
    failure: string;
    status: 'queued' | 'starting' | 'running' | 'succeeded' | 'failed';
    scheduled?: boolean;
    deep_research?: boolean;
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
            runId: run.id,
            deepResearch: run.deep_research,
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
    turn.lifecycle?.background_research ||
    turn.backgroundResearch;

type DeliveredReport = {
    id: string;
    lead: string;
    text: string;
    failed: boolean;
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
        const label = failed ? 'Research failed' : 'Research finished';
        const report = {
            id: reportID(turn),
            lead: excerpt ? `${label} · ${excerpt}` : label,
            text,
            failed,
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

function AssistantMarkdown({ text }: { text: string }) {
    return (
        <div className="assistant-prose">
            <Markdown
                remarkPlugins={[remarkGfm]}
                skipHtml
                disallowedElements={['img']}
                components={{
                    a: ({ href, children }) =>
                        href ? (
                            <a
                                href={href}
                                target={
                                    /^https?:\/\/|^\/\//i.test(href)
                                        ? '_blank'
                                        : undefined
                                }
                                rel="noopener noreferrer"
                            >
                                {children}
                            </a>
                        ) : (
                            children
                        ),
                    table: ({ children }) => (
                        <div className="overflow-x-auto">
                            <table className="border-collapse">
                                {children}
                            </table>
                        </div>
                    ),
                }}
            >
                {text}
            </Markdown>
        </div>
    );
}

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
    | { type: 'end'; run_id: string }
    | { type: 'error'; run_id: string; error?: string; finished_at?: string }
    | { type: 'ping' | 'pong' };

type QueuedPrompt = {
    replyId: number;
    prompt: string;
    deepResearch: boolean;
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
    | { kind: 'message'; seq: number; text: string }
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
            items.push({ kind: 'message', seq, text: event.assistant_message });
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

type ToolStep = AgentActivityStep & { failed: boolean };

const activityItems = (events: AgentEvent[], working: boolean): ToolStep[] => {
    const items: ToolStep[] = [];
    events.forEach((e, i) => {
        if (e.kind !== 'model_reply' || !e.tool_calls?.length) return;
        const next = events.findIndex(
            (event, index) => index > i && event.kind === 'model_reply',
        );
        const batch = events.slice(i + 1, next === -1 ? undefined : next);
        for (const call of e.tool_calls) {
            // A chat message is shown as a message, not counted as work.
            if (call.name === 'send_message') continue;
            const result = batch.find(
                (event) =>
                    event.kind === 'tool_result' && event.call_id === call.id,
            );
            const asked = batch.some(
                (e) => e.kind === 'approval_requested' && e.call_id === call.id,
            );
            const answered = batch.some(
                (e) => e.kind === 'approval_decided' && e.call_id === call.id,
            );
            const failed = result?.is_error === true;
            items.push({
                id: `tool-${i}-${call.id}`,
                type: 'step',
                label: toolLabel(call, !!result),
                status: result ? 'complete' : working ? 'active' : 'pending',
                failed,
                meta: failed
                    ? 'failed'
                    : !result && !working
                      ? 'did not finish'
                      : asked && !answered
                        ? call.name === 'ask_user'
                            ? 'waiting for your answer'
                            : 'needs your approval'
                        : undefined,
            });
        }
    });
    return items;
};

export default function Agent(props: AgentProps) {
    const [deepResearch, setDeepResearch] = useState(false);
    return (
        <Chat
            key={props.conversationID || (props.newChat ? 'new' : 'legacy')}
            {...props}
            deepResearch={deepResearch}
            toggleDeepResearch={() => setDeepResearch((active) => !active)}
        />
    );
}

const isStopping = (turn: Turn) =>
    turn.cancelling || turn.lifecycle?.cancel_requested;

function runStatusLabel(turn: Turn, connected: boolean, items: ToolStep[]) {
    if (turn.status !== 'queued' && turn.status !== 'working') return;
    if (isStopping(turn)) return 'Stopping…';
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
    return (
        items.findLast((item) => item.status === 'active')?.label ?? 'Thinking…'
    );
}

const elapsedSeconds = (startedAt: number) =>
    Math.round((performance.now() - startedAt) / 1000);

function RunWorkSummary({
    items,
    startedAt,
    seconds,
}: {
    items: ToolStep[];
    startedAt?: number;
    seconds?: number;
}) {
    const [elapsed, setElapsed] = useState(() =>
        startedAt === undefined ? 0 : elapsedSeconds(startedAt),
    );
    useEffect(() => {
        if (startedAt === undefined || seconds !== undefined) return;
        const timer = setInterval(
            () => setElapsed(elapsedSeconds(startedAt)),
            1000,
        );
        return () => clearInterval(timer);
    }, [startedAt, seconds]);

    const duration = seconds ?? (startedAt === undefined ? undefined : elapsed);
    const summary = [
        `${items.length} ${items.length === 1 ? 'step' : 'steps'}`,
    ];
    if (duration !== undefined) {
        const minutes = Math.floor(duration / 60);
        summary.push(
            minutes ? `${minutes}m ${duration % 60}s` : `${duration}s`,
        );
    }
    const failed = items.filter((item) => item.failed).length;
    if (failed) summary.push(`${failed} failed`);

    // The live status is separate so the step list can stay collapsed during work.
    return (
        <AgentActivity
            items={items}
            status="complete"
            summary={summary.join(' · ')}
        />
    );
}

function RunActivity({ turn, connected }: { turn: Turn; connected: boolean }) {
    const items = activityItems(turn.events ?? [], turn.status === 'working');
    const label = runStatusLabel(turn, connected, items);
    return (
        <>
            {label && (
                <p role="status" className="text-sm text-muted-foreground">
                    {label}
                </p>
            )}
            {items.length > 0 && (
                <RunWorkSummary
                    items={items}
                    startedAt={turn.startedAt}
                    seconds={turn.seconds}
                />
            )}
        </>
    );
}

function Chat({
    conversationID,
    runs,
    newChat,
    deepResearch,
    toggleDeepResearch,
}: AgentProps & {
    deepResearch: boolean;
    toggleDeepResearch: () => void;
}) {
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
    // Stop ends the chat reply first; background research survives it and
    // is stopped by a later press once nothing else is running.
    const stoppable = activeRuns.filter((t) => t.runId && !isStopping(t));
    const foreground = stoppable.filter((t) => !isBackground(t));
    const stoppableRuns = foreground.length ? foreground : stoppable;
    const [promptValue, setPromptValue] = useState('');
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
    const waitingForUser = turns.some(
        (t) =>
            t.status === 'working' &&
            timeline(t).some(
                (item) => item.kind === 'request' && !item.request.decided,
            ),
    );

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
                        deep_research: task.deepResearch,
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
                    after: -1,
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
                        events: [...(t.events ?? []), e],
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

    const submit = (prompt: string, researchMode = deepResearch) => {
        const text = prompt.trim();
        if (!text || navigating.current) return;
        const userId = nextId.current++;
        const replyId = nextId.current++;
        const initialHistory =
            legacy && !chat.current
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
            deepResearch: researchMode,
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
                deepResearch: researchMode,
            },
        ]);
        if (socket.current) sendPending(socket.current);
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

    return (
        <>
            <Head title="Agent" />
            <div className="flex h-full w-full flex-col px-4 pb-4">
                {started ? (
                    <>
                        <div className="mx-auto flex w-full max-w-3xl items-center gap-3 py-3">
                            <motion.div
                                layoutId="agent-orb"
                                transition={SPRING_LAYOUT}
                            >
                                <VoiceOrb
                                    activity={activity}
                                    className="w-10"
                                    aria-label="Agent activity"
                                />
                            </motion.div>
                            <span className="text-sm text-muted-foreground">
                                {waitingForUser
                                    ? 'Waiting for you'
                                    : loading
                                      ? connected
                                          ? 'Working…'
                                          : 'Reconnecting…'
                                      : 'Ready'}
                            </span>
                            {loading && (
                                <button
                                    type="button"
                                    disabled={changingChat}
                                    className="ml-auto text-sm text-muted-foreground underline-offset-4 hover:underline"
                                    onClick={() => submit('/status', false)}
                                >
                                    Check status
                                </button>
                            )}
                        </div>
                        <MessageScroller
                            navigation="rail"
                            busy={loading}
                            className="min-h-0 flex-1"
                            viewportClassName="px-1 py-4"
                            contentClassName="mx-auto min-h-full w-full max-w-3xl"
                        >
                            <MessageGroup spacing="default">
                                {rows.map((turn) =>
                                    'lead' in turn ? (
                                        <Message
                                            key={turn.id}
                                            id={turn.id}
                                            from="assistant"
                                            tabIndex={-1}
                                            animateIn
                                        >
                                            <div className="min-w-0">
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
                                                    <AssistantMarkdown
                                                        text={turn.text}
                                                    />
                                                )}
                                            </div>
                                        </Message>
                                    ) : turn.from === 'user' ? (
                                        <Message
                                            key={turn.id}
                                            from="user"
                                            animateIn
                                        >
                                            <MessageBubble variant="solid">
                                                <MessageBubbleContent>
                                                    {turn.text}
                                                </MessageBubbleContent>
                                            </MessageBubble>
                                        </Message>
                                    ) : (
                                        <div
                                            key={turn.id}
                                            id={turn.runId}
                                            className="flex min-w-0 flex-col items-start gap-2"
                                        >
                                            {timeline(
                                                turn,
                                                delivered.has(turn.id),
                                            ).map((item) => (
                                                <Message
                                                    key={`${item.kind}/${item.seq}`}
                                                    from="assistant"
                                                    animateIn
                                                >
                                                    {item.kind === 'message' ? (
                                                        <AssistantMarkdown
                                                            text={item.text}
                                                        />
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
                                            turn.status !== 'done' ? (
                                                <RunActivity
                                                    turn={turn}
                                                    connected={connected}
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
                                                                turn.deepResearch ??
                                                                    false,
                                                            )
                                                        }
                                                    >
                                                        Run again
                                                    </button>
                                                )}
                                        </div>
                                    ),
                                )}
                            </MessageGroup>
                        </MessageScroller>
                    </>
                ) : (
                    <div className="mx-auto flex w-full max-w-3xl flex-1 flex-col items-center justify-center gap-6 text-center">
                        <motion.div
                            layoutId="agent-orb"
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
                <GlowFrame
                    active={loading}
                    className="mx-auto mt-2 w-full max-w-3xl"
                >
                    <PromptInput
                        className="[&_button:focus-visible]:outline-2 [&_button:focus-visible]:outline-ring"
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
                            submit(prompt);
                            setPromptValue('');
                            if (deepResearch) toggleDeepResearch();
                        }}
                        leadingAction={
                            <button
                                type="button"
                                aria-pressed={deepResearch}
                                disabled={changingChat}
                                onClick={toggleDeepResearch}
                                title="Search multiple sources and review the evidence before answering"
                                className="inline-flex h-8 items-center gap-1.5 rounded-full border border-transparent px-2.5 text-xs font-medium text-muted-foreground hover:bg-muted focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-50 aria-pressed:border-primary/25 aria-pressed:bg-primary/10 aria-pressed:text-primary"
                            >
                                <Telescope
                                    aria-hidden="true"
                                    className="size-3.5"
                                />
                                Deep research
                            </button>
                        }
                        placeholder={
                            deepResearch
                                ? 'What should we research in depth?'
                                : 'Describe a hypothesis to research…'
                        }
                    />
                </GlowFrame>
            </div>
        </>
    );
}

Agent.layout = {
    breadcrumbs: [{ title: 'Agent', href: agent() }],
};
