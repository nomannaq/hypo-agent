import { useEffect, useState } from 'react';
import { Link } from '@inertiajs/react';
import { AssistantMarkdown } from '@/components/assistant-markdown';
import { Button } from '@/components/ui/button';
import {
    Dialog,
    DialogContent,
    DialogDescription,
    DialogTitle,
    DialogTrigger,
} from '@/components/ui/dialog';
import { companyWatchUpdates, schedules, startCompanyWatch } from '@/routes';

export function CompanyWatchAction({
    runId,
    subject,
}: {
    runId: string;
    subject?: string;
}) {
    const [open, setOpen] = useState(false);
    const [company, setCompany] = useState(
        subject && subject.length <= 80 && !subject.includes('\n')
            ? subject
            : '',
    );
    const [domain, setDomain] = useState('');
    const [time, setTime] = useState('09:00');
    const [pending, setPending] = useState(false);
    const [saved, setSaved] = useState(false);
    const [error, setError] = useState('');
    const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone;

    async function save() {
        if (pending) return;
        setPending(true);
        setError('');
        try {
            const response = await fetch(startCompanyWatch(runId), {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ company, domain, time, timezone }),
            });
            if (response.redirected || !response.ok) {
                const detail =
                    !response.redirected && response.status < 500
                        ? (await response.text()).trim()
                        : '';
                throw new Error(
                    detail || 'Could not schedule the company watch.',
                );
            }
            setSaved(true);
            setOpen(false);
        } catch (cause) {
            setError(
                cause instanceof Error
                    ? cause.message
                    : 'Could not schedule the company watch.',
            );
        } finally {
            setPending(false);
        }
    }

    if (saved) {
        return (
            <Link
                href={schedules.url()}
                className="text-sm underline underline-offset-4"
            >
                Manage daily watch
            </Link>
        );
    }
    return (
        <Dialog open={open} onOpenChange={setOpen}>
            <DialogTrigger asChild>
                <Button variant="outline" size="sm">
                    Watch daily
                </Button>
            </DialogTrigger>
            <DialogContent>
                <DialogTitle>Watch company personnel</DialogTitle>
                <DialogDescription>
                    Check public announcements for hires, departures, and role
                    changes. The first check sets the baseline.
                </DialogDescription>
                <form
                    className="space-y-3"
                    onSubmit={(event) => {
                        event.preventDefault();
                        void save();
                    }}
                >
                    <label className="grid gap-1 text-sm">
                        Company
                        <input
                            className="rounded-md border bg-background px-2 py-1.5"
                            value={company}
                            required
                            maxLength={120}
                            onChange={(event) => setCompany(event.target.value)}
                        />
                    </label>
                    <label className="grid gap-1 text-sm">
                        Official domain
                        <input
                            className="rounded-md border bg-background px-2 py-1.5"
                            value={domain}
                            required
                            placeholder="example.com"
                            onChange={(event) => setDomain(event.target.value)}
                        />
                    </label>
                    <label className="grid gap-1 text-sm">
                        Daily at
                        <input
                            type="time"
                            className="rounded-md border bg-background px-2 py-1.5"
                            value={time}
                            required
                            onChange={(event) => setTime(event.target.value)}
                        />
                    </label>
                    <p className="text-sm text-muted-foreground">{timezone}</p>
                    {error && (
                        <p role="alert" className="text-sm text-destructive">
                            {error}
                        </p>
                    )}
                    <Button type="submit" disabled={pending}>
                        {pending ? 'Scheduling…' : 'Start daily watch'}
                    </Button>
                </form>
            </DialogContent>
        </Dialog>
    );
}

type Update = { id: string; report: string; checked_at: string };

export function CompanyWatchUpdates({ chat }: { chat?: string }) {
    const [updates, setUpdates] = useState<Update[]>([]);
    useEffect(() => {
        if (!chat) return;
        const controller = new AbortController();
        let loading = false;
        const refresh = async () => {
            if (loading || document.hidden) return;
            loading = true;
            try {
                const response = await fetch(companyWatchUpdates(chat), {
                    signal: controller.signal,
                });
                if (response.ok && !response.redirected) {
                    const data = (await response.json()) as Update[] | null;
                    setUpdates(data?.toReversed() ?? []);
                }
            } catch {
                // The next refresh can recover a temporary connection failure.
            } finally {
                loading = false;
            }
        };
        void refresh();
        const timer = window.setInterval(() => void refresh(), 30_000);
        document.addEventListener('visibilitychange', refresh);
        return () => {
            controller.abort();
            window.clearInterval(timer);
            document.removeEventListener('visibilitychange', refresh);
        };
    }, [chat]);
    return updates.map((update) => (
        <article key={update.id} id={update.id} className="space-y-2 py-3">
            <time
                dateTime={update.checked_at}
                className="text-xs text-muted-foreground"
            >
                {new Date(update.checked_at).toLocaleString()}
            </time>
            <AssistantMarkdown text={update.report} />
        </article>
    ));
}
