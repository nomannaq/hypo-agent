import { Head, Link, router } from '@inertiajs/react';
import { ArrowUpRight, CalendarClock, ChevronDown } from 'lucide-react';
import { useState } from 'react';
import { Button } from '@/components/ui/button';
import {
    agentChat,
    cancelSchedule,
    schedules as schedulesRoute,
} from '@/routes';

type Schedule = {
    id: string;
    conversation_id: string;
    prompt: string;
    fire_at: string;
    timezone: string;
    status: 'pending' | 'fired' | 'missed' | 'cancelled';
    run_id?: string;
    company_watch?: boolean;
    repeat: 'once' | 'daily' | 'weekly';
    last_occurrence?: {
        status: 'fired' | 'missed';
        reason?: 'expired' | 'overlap';
        watch_outcome?:
            | 'baseline'
            | 'quiet'
            | 'changed'
            | 'failed'
            | 'queued'
            | 'starting'
            | 'running';
    };
};

const labels: Record<Schedule['status'], string> = {
    pending: 'Pending',
    fired: 'Run created',
    missed: 'Missed',
    cancelled: 'Cancelled',
};

const frequencies: Record<Schedule['repeat'], string> = {
    once: 'One-time',
    daily: 'Daily',
    weekly: 'Weekly',
};

const statusColors: Record<Schedule['status'], string> = {
    pending: 'bg-teal-500/10 text-teal-800 dark:text-teal-300',
    fired: 'bg-sky-500/10 text-sky-800 dark:text-sky-300',
    missed: 'bg-amber-500/10 text-amber-800 dark:text-amber-300',
    cancelled: 'bg-muted text-muted-foreground',
};

const watchLabels = {
    baseline: 'Baseline recorded',
    quiet: 'No new verified personnel changes',
    changed: 'Personnel changes posted',
    failed: 'Check failed',
    queued: 'Check queued',
    starting: 'Check starting',
    running: 'Check in progress',
};

const chatLink = (entry: Schedule) =>
    agentChat(entry.conversation_id) +
    (entry.run_id &&
    (!entry.company_watch || entry.last_occurrence?.watch_outcome === 'changed')
        ? `#${entry.run_id}`
        : '');

export default function Schedules({ schedules }: { schedules: Schedule[] }) {
    const [cancelling, setCancelling] = useState<string>();
    const [message, setMessage] = useState('');
    const [conflict, setConflict] = useState<Schedule>();
    const cancel = async (entry: Schedule) => {
        setCancelling(entry.id);
        setMessage('');
        setConflict(undefined);
        try {
            const res = await fetch(cancelSchedule(entry.id).url, {
                method: 'DELETE',
            });
            if (res.status === 409) {
                const current: Schedule = await res.json();
                setMessage(
                    current.status === 'fired'
                        ? 'This task has already been queued.'
                        : 'This schedule has already ended.',
                );
                setConflict(current);
            } else if (!res.ok) {
                throw new Error();
            }
            router.reload({ only: ['schedules'] });
        } catch {
            setMessage('Could not cancel this schedule. Try again.');
        } finally {
            setCancelling(undefined);
        }
    };

    return (
        <section className="mx-auto w-full max-w-4xl space-y-7 px-4 py-5 sm:px-8 sm:py-8">
            <Head title="Schedules" />
            <header className="flex items-start gap-3">
                <span className="grid size-10 shrink-0 place-items-center rounded-xl bg-teal-500/10 text-teal-800 dark:text-teal-300">
                    <CalendarClock aria-hidden="true" className="size-5" />
                </span>
                <div className="space-y-1">
                    <h1 className="text-2xl font-semibold tracking-tight">
                        Schedules
                    </h1>
                    <p className="text-sm text-muted-foreground">
                        Ask in a chat to schedule a reminder or research task.
                    </p>
                </div>
            </header>
            {message && (
                <p role="status" className="text-sm">
                    {message}{' '}
                    {conflict?.run_id && (
                        <Link className="underline" href={chatLink(conflict)}>
                            View run
                        </Link>
                    )}
                </p>
            )}
            {schedules.length === 0 ? (
                <p className="text-sm text-muted-foreground">
                    No schedules yet.
                </p>
            ) : (
                <ul className="grid gap-3">
                    {schedules.map((entry) => {
                        const prompt = entry.prompt.trim();
                        const firstLine = prompt.split('\n', 1)[0];
                        const title =
                            firstLine.length > 132
                                ? firstLine
                                      .slice(0, 132)
                                      .replace(/\s+\S*$/, '')
                                      .trimEnd() + '…'
                                : firstLine;
                        return (
                            <li
                                key={entry.id}
                                className="min-w-0 space-y-3 rounded-xl bg-card p-4 ring-1 ring-border/70 ring-inset sm:p-5"
                            >
                                <div className="space-y-2">
                                    <div className="flex flex-wrap items-center gap-2 text-xs">
                                        <span
                                            className={`inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 font-medium ${statusColors[entry.status]}`}
                                        >
                                            <span
                                                aria-hidden="true"
                                                className="size-1.5 rounded-full bg-current"
                                            />
                                            {labels[entry.status]}
                                        </span>
                                        <span className="text-muted-foreground">
                                            {frequencies[entry.repeat]}
                                        </span>
                                    </div>
                                    <h2 className="font-medium [overflow-wrap:anywhere]">
                                        {title}
                                    </h2>
                                    <p className="text-sm text-muted-foreground">
                                        {entry.repeat !== 'once' &&
                                            entry.status === 'pending' &&
                                            'Next: '}
                                        <time dateTime={entry.fire_at}>
                                            {new Intl.DateTimeFormat(
                                                undefined,
                                                {
                                                    dateStyle: 'medium',
                                                    timeStyle: 'short',
                                                    timeZone: entry.timezone,
                                                },
                                            ).format(new Date(entry.fire_at))}
                                        </time>{' '}
                                        {entry.timezone}
                                    </p>
                                    {entry.last_occurrence?.status ===
                                        'missed' && (
                                        <p className="text-sm text-muted-foreground">
                                            {entry.last_occurrence.reason ===
                                            'overlap'
                                                ? 'Last occurrence skipped while its previous run was active.'
                                                : 'Last occurrence missed its delivery window.'}
                                        </p>
                                    )}
                                    {entry.last_occurrence?.watch_outcome && (
                                        <p className="text-sm text-muted-foreground">
                                            {
                                                watchLabels[
                                                    entry.last_occurrence
                                                        .watch_outcome
                                                ]
                                            }
                                        </p>
                                    )}
                                </div>
                                {title !== prompt && (
                                    <details className="group text-sm">
                                        <summary className="inline-flex cursor-pointer list-none items-center gap-1 rounded text-muted-foreground hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring [&::-webkit-details-marker]:hidden">
                                            <ChevronDown
                                                aria-hidden="true"
                                                className="size-4 group-open:rotate-180"
                                            />
                                            Task details
                                        </summary>
                                        <p className="mt-2 rounded-lg bg-muted/55 px-3 py-2 leading-relaxed [overflow-wrap:anywhere] whitespace-pre-wrap text-muted-foreground">
                                            {prompt}
                                        </p>
                                    </details>
                                )}
                                <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border/60 pt-2">
                                    <Link
                                        href={chatLink(entry)}
                                        className="inline-flex min-h-8 items-center gap-1 rounded text-sm font-medium text-teal-800 underline-offset-4 hover:underline focus-visible:outline-2 focus-visible:outline-ring dark:text-teal-300"
                                    >
                                        {entry.company_watch
                                            ? 'Open chat'
                                            : entry.run_id
                                              ? entry.repeat === 'once'
                                                  ? 'View run'
                                                  : 'View latest run'
                                              : 'Open chat'}
                                        <ArrowUpRight
                                            aria-hidden="true"
                                            className="size-3.5"
                                        />
                                    </Link>
                                    {entry.status === 'pending' && (
                                        <Button
                                            variant="ghost"
                                            size="sm"
                                            className="text-muted-foreground hover:text-foreground"
                                            disabled={!!cancelling}
                                            onClick={() => cancel(entry)}
                                        >
                                            {entry.company_watch
                                                ? 'Stop watching'
                                                : 'Cancel'}
                                        </Button>
                                    )}
                                </div>
                            </li>
                        );
                    })}
                </ul>
            )}
        </section>
    );
}

Schedules.layout = {
    breadcrumbs: [{ title: 'Schedules', href: schedulesRoute() }],
};
