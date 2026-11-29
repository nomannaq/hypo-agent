import { Head, Link, router } from '@inertiajs/react';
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
        <section className="mx-auto w-full max-w-5xl space-y-6 px-4 py-5 sm:px-8 sm:py-8">
            <Head title="Schedules" />
            <header className="space-y-1">
                <h1 className="text-2xl font-semibold tracking-tight">
                    Schedules
                </h1>
                <p className="text-sm text-muted-foreground">
                    Ask in a chat to schedule a reminder or research task.
                </p>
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
                <ul className="divide-y divide-border/60 border-t border-border/60">
                    {schedules.map((entry) => (
                        <li
                            key={entry.id}
                            className="flex flex-wrap items-start justify-between gap-x-6 gap-y-3 py-4"
                        >
                            <div className="min-w-0 flex-1 basis-56 space-y-1.5">
                                <p className="font-medium break-words whitespace-pre-wrap">
                                    {entry.prompt}
                                </p>
                                <p className="text-sm text-muted-foreground">
                                    {entry.repeat !== 'once' &&
                                        entry.status === 'pending' &&
                                        'Next: '}
                                    <time dateTime={entry.fire_at}>
                                        {new Intl.DateTimeFormat(undefined, {
                                            dateStyle: 'medium',
                                            timeStyle: 'short',
                                            timeZone: entry.timezone,
                                        }).format(new Date(entry.fire_at))}
                                    </time>{' '}
                                    {entry.timezone} ·{' '}
                                    {frequencies[entry.repeat]} ·{' '}
                                    {labels[entry.status]}
                                </p>
                                {entry.last_occurrence?.status === 'missed' && (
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
                                <Link
                                    href={chatLink(entry)}
                                    className="text-sm underline"
                                >
                                    {entry.company_watch
                                        ? 'Open chat'
                                        : entry.run_id
                                          ? entry.repeat === 'once'
                                              ? 'View run'
                                              : 'View latest run'
                                          : 'Open chat'}
                                </Link>
                            </div>
                            {entry.status === 'pending' && (
                                <Button
                                    variant="ghost"
                                    size="sm"
                                    disabled={!!cancelling}
                                    onClick={() => cancel(entry)}
                                >
                                    {entry.company_watch
                                        ? 'Stop watching'
                                        : 'Cancel'}
                                </Button>
                            )}
                        </li>
                    ))}
                </ul>
            )}
        </section>
    );
}

Schedules.layout = {
    breadcrumbs: [{ title: 'Schedules', href: schedulesRoute() }],
};
