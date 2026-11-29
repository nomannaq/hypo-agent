import { useState } from 'react';
import { Button } from '@/components/ui/button';
import {
    Dialog,
    DialogContent,
    DialogDescription,
    DialogTitle,
} from '@/components/ui/dialog';
import { enrichmentJobs, enrichmentSheets } from '@/routes';
import type { EnrichmentCellResult } from './enrichment-cell-evidence';

export type SheetDocument = {
    table: { headers: string[]; rows: string[][] };
    identifier: number;
    evidence: Record<string, EnrichmentCellResult>;
    discoveredRows: number[];
};
export type SavedSheet = {
    id: string;
    title: string;
    revision: number;
    document?: SheetDocument;
};
export type DiscoveryScope = {
    kind: 'company' | 'people';
    company?: string;
    domain?: string;
    role?: string;
    location?: string;
    industry?: string;
};
export type GridSelection = {
    mode: 'fill' | 'discover';
    row?: number;
    column?: number;
    discovery?: DiscoveryScope;
};
export type EnrichmentJob = {
    id: string;
    status: string;
    created_at: string;
    table: SheetDocument['table'];
    selection?: GridSelection;
    discovered_rows?: number[];
    column_order?: number[];
};

export async function fetchEnrichmentJSON<T>(
    url: string,
    options?: RequestInit,
): Promise<T> {
    const response = await fetch(url, options);
    if (!response.ok || response.redirected) {
        const message =
            !response.redirected && response.status < 500
                ? (await response.text()).trim()
                : '';
        throw new Error(message || 'Could not load the enrichment data.');
    }
    return (await response.json()) as T;
}

export function EnrichmentLibrary({
    current,
    disabled,
    getDocument,
    onSaved,
    onOpenSheet,
    onOpenJob,
}: {
    current?: SavedSheet;
    disabled: boolean;
    getDocument: () => SheetDocument;
    onSaved: (sheet: SavedSheet) => void;
    onOpenSheet: (sheet: SavedSheet) => void;
    onOpenJob: (job: EnrichmentJob) => void;
}) {
    const [open, setOpen] = useState(false);
    const [busy, setBusy] = useState(false);
    const [title, setTitle] = useState('');
    const [sheets, setSheets] = useState<SavedSheet[]>([]);
    const [jobs, setJobs] = useState<EnrichmentJob[]>([]);
    const [error, setError] = useState('');
    const [status, setStatus] = useState('');

    async function perform(action: () => Promise<void>) {
        setBusy(true);
        setError('');
        setStatus('');
        try {
            await action();
        } catch (cause) {
            setError(
                cause instanceof Error
                    ? cause.message
                    : 'Could not complete the request.',
            );
        } finally {
            setBusy(false);
        }
    }

    async function loadLibrary() {
        setOpen(true);
        setTitle(current?.title ?? '');
        const [saved, recent] = await Promise.all([
            fetchEnrichmentJSON<SavedSheet[]>(enrichmentSheets()),
            fetchEnrichmentJSON<EnrichmentJob[]>(enrichmentJobs()),
        ]);
        setSheets(saved);
        setJobs(recent);
    }

    async function save(copy: boolean) {
        const id = !copy && current ? current.id : crypto.randomUUID();
        const sheet = await fetchEnrichmentJSON<SavedSheet>(
            enrichmentSheets(id),
            {
                method: 'PUT',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({
                    title,
                    revision: !copy && current ? current.revision : 0,
                    document: getDocument(),
                }),
            },
        );
        onSaved(sheet);
        setSheets((saved) => [
            sheet,
            ...saved.filter((item) => item.id !== sheet.id),
        ]);
        setStatus('Sheet saved.');
    }

    return (
        <>
            <Button
                type="button"
                variant="ghost"
                size="sm"
                disabled={disabled || busy}
                onClick={() => void perform(loadLibrary)}
            >
                {current?.title || 'Sheets and runs'}
            </Button>
            <Dialog open={open} onOpenChange={setOpen}>
                <DialogContent className="max-h-[85dvh] overflow-y-auto">
                    <DialogTitle>Enrichment sheets and runs</DialogTitle>
                    <DialogDescription>
                        Save the current sheet or reopen a saved sheet or recent
                        run.
                    </DialogDescription>
                    <div className="flex flex-wrap items-end gap-2">
                        <label className="min-w-36 flex-1 text-xs text-muted-foreground">
                            Sheet name
                            <input
                                className="mt-1 block w-full rounded-md border px-2 py-1.5 text-sm text-foreground"
                                value={title}
                                maxLength={100}
                                onChange={(event) =>
                                    setTitle(event.target.value)
                                }
                            />
                        </label>
                        <Button
                            type="button"
                            size="sm"
                            disabled={busy || !title.trim()}
                            onClick={() => void perform(() => save(false))}
                        >
                            Save sheet
                        </Button>
                        {current && (
                            <Button
                                type="button"
                                size="sm"
                                variant="outline"
                                disabled={busy || !title.trim()}
                                onClick={() => void perform(() => save(true))}
                            >
                                Save copy
                            </Button>
                        )}
                    </div>
                    {error && (
                        <p role="alert" className="text-sm text-destructive">
                            {error}
                        </p>
                    )}
                    <p
                        role="status"
                        className="text-sm text-muted-foreground empty:hidden"
                    >
                        {busy ? 'Loading…' : status}
                    </p>
                    <section className="space-y-1">
                        <h3 className="text-sm font-medium">Saved sheets</h3>
                        {sheets.length === 0 && (
                            <p className="text-sm text-muted-foreground">
                                No saved sheets yet.
                            </p>
                        )}
                        {sheets.map((sheet) => (
                            <Button
                                key={sheet.id}
                                type="button"
                                variant="ghost"
                                size="sm"
                                disabled={busy}
                                className="block w-full truncate text-left"
                                onClick={() =>
                                    void perform(async () => {
                                        onOpenSheet(
                                            await fetchEnrichmentJSON<SavedSheet>(
                                                enrichmentSheets(sheet.id),
                                            ),
                                        );
                                        setOpen(false);
                                    })
                                }
                            >
                                {sheet.title}
                            </Button>
                        ))}
                    </section>
                    <section className="space-y-1">
                        <h3 className="text-sm font-medium">Recent runs</h3>
                        {jobs.length === 0 && (
                            <p className="text-sm text-muted-foreground">
                                No runs yet.
                            </p>
                        )}
                        {jobs.map((job) => (
                            <Button
                                key={job.id}
                                type="button"
                                variant="ghost"
                                size="sm"
                                disabled={busy}
                                className="flex w-full justify-between"
                                onClick={() =>
                                    void perform(async () => {
                                        onOpenJob(
                                            await fetchEnrichmentJSON<EnrichmentJob>(
                                                enrichmentJobs(job.id),
                                            ),
                                        );
                                        setOpen(false);
                                    })
                                }
                            >
                                <span>
                                    {new Date(job.created_at).toLocaleString()}
                                </span>
                                <span className="text-muted-foreground capitalize">
                                    {job.status}
                                </span>
                            </Button>
                        ))}
                    </section>
                </DialogContent>
            </Dialog>
        </>
    );
}
