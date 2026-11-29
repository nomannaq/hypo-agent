export type ToolCall = { id: string; name: string; args?: unknown };

// One agent.Event from the run's stream (internal/agent/events.go).
export type AgentEvent = {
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
    usage?: { prompt_tokens: number; completion_tokens: number };
};

const host = (url: string) => {
    try {
        return new URL(url).host;
    } catch {
        return url; // not a URL: show it as given
    }
};

// A step label for a tool call, from its arguments when we know the tool:
// [while running, once done].
export const toolLabel = (call: ToolCall, done: boolean) => {
    const a = (call.args ?? {}) as {
        query?: string;
        url?: string;
        element_index?: number;
        text?: string;
        option?: string;
        key?: string;
        direction?: string;
        row?: number;
    };
    const el = `element ${a.element_index ?? '?'}`;
    const labels: Record<string, [string, string]> = {
        enrich_row: [
            `Enriching row ${a.row ?? ''}`,
            `Checked row ${a.row ?? ''}`,
        ],
        web_search: a.query
            ? [`Searching “${a.query}”`, `Searched “${a.query}”`]
            : ['Searching the web', 'Searched the web'],
        browse: [
            `Reading ${host(a.url ?? 'page')}`,
            `Read ${host(a.url ?? 'page')}`,
        ],
        browser_open: [
            `Opening ${host(a.url ?? 'page')}`,
            `Opened ${host(a.url ?? 'page')}`,
        ],
        browser_snapshot: ['Looking at the page', 'Looked at the page'],
        browser_click: [`Clicking ${el}`, `Clicked ${el}`],
        browser_type: [`Typing “${a.text ?? ''}”`, `Typed “${a.text ?? ''}”`],
        browser_select: [
            `Choosing “${a.option ?? ''}”`,
            `Chose “${a.option ?? ''}”`,
        ],
        browser_press: [`Pressing ${a.key ?? ''}`, `Pressed ${a.key ?? ''}`],
        browser_scroll: [
            `Scrolling ${a.direction ?? ''}`,
            `Scrolled ${a.direction ?? ''}`,
        ],
        browser_back: ['Going back', 'Went back'],
        browser_wait: [
            `Waiting for “${a.text ?? ''}”`,
            `Waited for “${a.text ?? ''}”`,
        ],
        browser_screenshot: ['Taking a screenshot', 'Took a screenshot'],
        todo_write: ['Updating the plan', 'Updated the plan'],
        search_tools: ['Looking up tools', 'Looked up tools'],
        ask_user: ['Asking you', 'Asked you'],
        read_skill: ['Loading a skill', 'Loaded a skill'],
        schedule: ['Scheduling a task', 'Scheduled a task'],
        remember: ['Saving a memory', 'Saved a memory'],
        recall: ['Searching saved memories', 'Searched saved memories'],
        session_search: ['Searching past chats', 'Searched past chats'],
        research: ['Researching topics', 'Researched topics'],
    };
    const stage = researchStage(call.name);
    if (stage) return researchStages[stage][done ? 2 : 1];
    const [running, finished] = labels[call.name] ?? [
        `Running ${call.name}`,
        `Ran ${call.name}`,
    ];
    return done ? finished : running;
};

export const researchStages = {
    plan: [
        'Plan the research',
        'Planning the research',
        'Planned the research',
    ],
    collect: [
        'Collect sources',
        'Collecting sources',
        'Collected initial evidence',
    ],
    investigate: [
        'Investigate findings and gaps',
        'Investigating findings and gaps',
        'Investigated findings and gaps',
    ],
    draft: ['Draft the report', 'Drafting the report', 'Drafted the report'],
    review: [
        'Review citations and conclusions',
        'Reviewing citations and conclusions',
        'Reviewed citations and conclusions',
    ],
    report: [
        'Finalize the report',
        'Finalizing the report',
        'Finalized the report',
    ],
} as const;

type ResearchStage = keyof typeof researchStages;

export function researchStage(tool: string): ResearchStage | undefined {
    const stage = tool.slice('deep_research_'.length);
    if (
        tool.startsWith('deep_research_') &&
        Object.hasOwn(researchStages, stage)
    ) {
        return stage as ResearchStage;
    }
}

export type RunChild = {
    id: string;
    title: string;
    events: AgentEvent[];
    stage?: ResearchStage;
};

export type RunJournal = {
    events?: AgentEvent[];
    children?: RunChild[];
};

export type ToolStep = {
    id: string;
    call: ToolCall;
    result?: AgentEvent;
    waiting?: boolean;
};

export function toolSteps(events: AgentEvent[] = []): ToolStep[] {
    const steps: ToolStep[] = [];
    const batch = new Map<string, ToolStep>();

    for (const [index, event] of events.entries()) {
        if (event.kind === 'model_reply') {
            batch.clear(); // Call IDs can repeat on the next model reply.
            for (const call of event.tool_calls ?? []) {
                if (call.name === 'send_message') continue;
                const step = { id: `${event.seq ?? index}/${call.id}`, call };
                batch.set(call.id, step);
                steps.push(step);
            }
        }
        const step = event.call_id ? batch.get(event.call_id) : undefined;
        if (!step) continue;
        if (event.kind === 'approval_requested') step.waiting = true;
        if (event.kind === 'approval_decided') step.waiting = false;
        if (event.kind === 'tool_result') step.result = event;
    }

    return steps;
}

export function stageForChild(
    child: RunChild,
    stages: ReadonlySet<ResearchStage>,
) {
    if (
        child.stage === 'collect' ||
        child.stage === 'investigate' ||
        child.stage === 'review'
    ) {
        return child.stage;
    }
    // Saved children have no stage metadata. Follow-up and review use fixed lane titles.
    if (
        stages.has('investigate') &&
        ['Primary evidence', 'Contrary evidence and gaps'].includes(child.title)
    ) {
        return 'investigate';
    }
    if (
        stages.has('review') &&
        ['Citation review', 'Independent critique'].includes(child.title)
    ) {
        return 'review';
    }
    if (stages.has('collect')) return 'collect';
}

function webUrl(raw: string) {
    try {
        const url = new URL(raw);
        if (url.protocol === 'http:' || url.protocol === 'https:') return url;
    } catch {
        // Old or truncated results may have no usable URL.
    }
}

type Source = { id: string; title: string; domain: string; url: string };

function source(raw: string, title: string): Source | undefined {
    const url = webUrl(raw);
    if (url) {
        return {
            id: url.href,
            url: url.href,
            domain: url.hostname,
            title: title || url.hostname,
        };
    }
}

function atDisplayLimit(text: string) {
    return text.length >= 1500 && Array.from(text).length >= 1500;
}

export function searchResults(text: string) {
    const capped = atDisplayLimit(text);
    if (text.startsWith('No results for "') && text.endsWith('".'))
        return { count: 0, capped, results: [] };

    let count = 0;
    const results: Source[] = [];
    for (const match of text.matchAll(
        /^(\d+)\. ([^\r\n]*)\r?\n[ \t]+(\S+)(?=\r?$)/gm,
    )) {
        const [, rank, title, url] = match;
        if (Number(rank) !== count + 1) continue;
        count++;
        if (
            Number(rank) > 3 ||
            (capped && match.index + match[0].length === text.length)
        )
            continue;
        const result = source(url, title.trim());
        if (result) results.push({ ...result, id: rank });
    }
    return count ? { count, capped, results } : undefined;
}

export function browseSource(step: ToolStep) {
    if (step.result?.is_error || !step.result?.text) return;
    const text = step.result.text;
    const [heading, url = '', ...body] = text.split(/\r?\n/);
    if (heading.startsWith('# ') && (body.length || !atDisplayLimit(text))) {
        return source(url.trim(), heading.slice(2).trim());
    }
}

export function runSources({ events, children }: RunJournal) {
    const sources = new Map<string, Source>();
    for (const journal of [
        events,
        ...(children ?? []).map((child) => child.events),
    ]) {
        for (const step of toolSteps(journal)) {
            if (step.call.name !== 'browse') continue;
            const page = browseSource(step);
            if (page && !sources.has(page.url)) sources.set(page.url, page);
        }
    }
    return [...sources.values()];
}
