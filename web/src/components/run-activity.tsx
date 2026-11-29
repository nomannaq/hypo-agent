import { useState } from 'react';
import {
    AgentActivity,
    agentActivityMessages,
    type AgentActivityItem,
} from '@/components/agents/agent-activity';
import { ActivityRow } from '@/components/agents/agent-activity/activity-row';
import { Citations } from '@/components/agents/citations';
import { AgentProgress } from '@/components/agents/loading-states/agent-progress';
import { TodoList, type TodoItem } from '@/components/agents/todo-list';
import { useMessages } from '@/lib/i18n';
import {
    browseSource,
    researchStage,
    researchStages,
    runSources,
    searchResults,
    stageForChild,
    toolLabel,
    toolSteps,
    type RunJournal,
    type ToolStep,
} from './run-activity-data';

type ActivityTurn = RunJournal & {
    status?: 'queued' | 'working' | 'done' | 'error';
    deepResearch?: boolean;
    latestChildId?: string;
    createdAt?: string;
    finishedAt?: string;
    startedAt?: number;
    seconds?: number;
};

function workItem(step: ToolStep, working: boolean): AgentActivityItem {
    const { id, call, result, waiting } = step;
    const args = call.args as { query?: string; url?: string } | undefined;
    const outcome = result?.is_error
        ? 'Failed'
        : !result && !working
          ? 'Did not finish'
          : undefined;

    if (call.name === 'web_search') {
        const query = args?.query || 'Web search';
        const search =
            result?.text && !result.is_error
                ? searchResults(result.text)
                : undefined;
        const count =
            search &&
            `${search.count}${search.capped ? '+' : ''} ${search.count === 1 && !search.capped ? 'result' : 'results'}`;
        return {
            id,
            type: 'search',
            query: (
                <span className="flex min-w-0 items-baseline gap-2">
                    <span className="truncate" title={query}>
                        {query}
                    </span>
                    {(outcome || count) && (
                        <span className="shrink-0 text-xs text-muted-foreground">
                            {outcome || count}
                        </span>
                    )}
                </span>
            ),
            results: search?.results.map(({ id, title, domain }) => ({
                id,
                title,
                domain,
            })),
        };
    }

    if (call.name === 'browse') {
        const page = browseSource(step);
        const target = page
            ? `${page.title} · ${page.domain}`
            : args?.url || 'Page';
        return {
            id,
            type: 'tool',
            action: outcome
                ? result?.is_error
                    ? 'Read failed'
                    : outcome
                : result
                  ? 'read'
                  : 'Reading',
            target: <span title={target}>{target}</span>,
        };
    }

    return {
        id,
        type: 'step',
        label: toolLabel(call, !!result && !result.is_error),
        status: result && !result.is_error ? 'complete' : 'pending',
        meta:
            outcome ??
            (waiting
                ? call.name === 'ask_user'
                    ? 'Waiting for your answer'
                    : 'Needs your approval'
                : undefined),
    };
}

function WorkProgress({ label, turn }: { label: string; turn: ActivityTurn }) {
    const [initialSeconds] = useState(() => {
        const created = Date.parse(turn.createdAt ?? '');
        if (Number.isFinite(created))
            return Math.max(0, (Date.now() - created) / 1000);
        return turn.startedAt === undefined
            ? 0
            : (performance.now() - turn.startedAt) / 1000;
    });
    return (
        <AgentProgress
            label={label}
            initialSeconds={initialSeconds}
            className="h-7 max-w-full gap-2 motion-reduce:[&_[aria-hidden=true]>span]:opacity-70! [&>span:first-child]:size-3.5 [&>span:last-child]:shrink-0 [&>span:last-child]:text-xs [&>span:last-child]:whitespace-nowrap [&>span:nth-child(2)]:truncate"
        />
    );
}

export function RunActivity({
    turn,
    statusLabel,
}: {
    turn: ActivityTurn;
    statusLabel?: string;
}) {
    const t = useMessages('agentActivity', agentActivityMessages);
    const working = turn.status === 'working' || turn.status === 'queued';
    const rootSteps = toolSteps(turn.events);
    const stages = new Map(
        rootSteps.flatMap((step) => {
            const stage = researchStage(step.call.name);
            return stage ? [[stage, step] as const] : [];
        }),
    );
    const stageNames = new Set(stages.keys());
    const children = (turn.children ?? []).map((child) => {
        const last = child.events.at(-1);
        return {
            ...child,
            group: stageForChild(child, stageNames),
            working:
                working &&
                last?.kind !== 'failed' &&
                !(last?.kind === 'model_reply' && !last.tool_calls?.length),
            steps: toolSteps(child.events),
        };
    });

    // The activity viewport follows the end of the list. Keep the latest
    // updating worker at the end of its group when workers interleave.
    const latest = working
        ? children.findIndex((child) => child.id === turn.latestChildId)
        : -1;
    if (latest >= 0 && latest !== children.length - 1) {
        children.push(...children.splice(latest, 1));
    }

    const plan = Object.keys(researchStages).map((key): TodoItem => {
        const stage = key as keyof typeof researchStages;
        const step = stages.get(stage);
        return {
            id: stage,
            title: researchStages[stage][0],
            status: !step
                ? 'pending'
                : step.result?.is_error ||
                    (!step.result && turn.status === 'error')
                  ? 'cancelled'
                  : step.result
                    ? 'completed'
                    : working
                      ? 'in-progress'
                      : 'pending',
        };
    });

    const childItem = (
        child: (typeof children)[number],
    ): AgentActivityItem => ({
        id: child.id,
        type: 'text',
        content: (
            <div className="border-l pl-2">
                <div className="font-medium break-words text-foreground">
                    {child.title || 'Research worker'}
                </div>
                {child.steps.length > 0 && (
                    <div role="list">
                        {child.steps.map((step) => (
                            <div key={step.id} role="listitem">
                                <ActivityRow
                                    item={workItem(step, child.working)}
                                    t={t}
                                />
                            </div>
                        ))}
                    </div>
                )}
            </div>
        ),
    });
    const items = rootSteps.map((step): AgentActivityItem => {
        const stage = researchStage(step.call.name);
        if (!stage) return workItem(step, working);
        return {
            id: step.id,
            type: 'text',
            content: (
                <>
                    <ActivityRow item={workItem(step, working)} t={t} />
                    {children
                        .filter((child) => child.group === stage)
                        .map((child) => (
                            <ActivityRow
                                key={child.id}
                                item={childItem(child)}
                                t={t}
                            />
                        ))}
                </>
            ),
        };
    });
    items.push(...children.filter((child) => !child.group).map(childItem));

    const active = rootSteps.find((step) => !step.result);
    const activeChild = children.findLast((child) => child.working);
    const current = activeChild?.steps.find((step) => !step.result) ?? active;
    const label =
        statusLabel ?? (current ? toolLabel(current.call, false) : 'Thinking…');
    const finished =
        Date.parse(turn.finishedAt ?? '') - Date.parse(turn.createdAt ?? '');
    const duration = Number.isFinite(finished)
        ? Math.max(0, Math.round(finished / 1000))
        : turn.seconds;
    const summary =
        duration === undefined
            ? 'Activity'
            : `Activity · ${duration < 60 ? `${duration}s` : `${Math.floor(duration / 60)}m ${duration % 60}s`}`;

    return (
        <>
            {turn.deepResearch && (
                <TodoList
                    items={plan}
                    title="Research plan"
                    defaultOpen={working}
                    maxHeight={360}
                    labels={{ cancelled: 'Failed' }}
                />
            )}
            {working && (
                <WorkProgress
                    key={turn.createdAt ?? turn.startedAt}
                    label={label}
                    turn={turn}
                />
            )}
            {items.length > 0 && (
                <AgentActivity
                    items={items}
                    status={working ? 'working' : 'complete'}
                    collapseOnComplete
                    maxHeight={256}
                    summary={summary}
                    activeLabel="Activity"
                    renderWorkingStatus={({ label }) => label}
                    className="[&>[role=status]]:hidden"
                />
            )}
        </>
    );
}

export function RunSources({ turn }: { turn: RunJournal }) {
    const citations = runSources(turn);
    return citations.length ? (
        <Citations citations={citations} defaultOpen={false} />
    ) : null;
}
