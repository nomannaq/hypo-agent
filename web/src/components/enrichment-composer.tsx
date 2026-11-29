import {
    ClipboardPaste,
    Download,
    LoaderCircle,
    Minus,
    Plus,
} from 'lucide-react';
import { motion, useReducedMotion } from 'motion/react';
import { type ReactNode, useEffect, useRef, useState } from 'react';
import { Button } from '@/components/ui/button';
import {
    EnrichmentLibrary,
    fetchEnrichmentJSON,
    type DiscoveryScope,
    type EnrichmentJob,
    type GridSelection,
    type SavedSheet,
    type SheetDocument,
} from '@/components/enrichment-library';
import {
    Dialog,
    DialogContent,
    DialogDescription,
    DialogTitle,
} from '@/components/ui/dialog';
import {
    CellEvidence,
    type EnrichmentCellResult,
} from '@/components/enrichment-cell-evidence';
import {
    enrichmentPreview,
    enrichmentResult,
    runEvents,
    startEnrichment,
} from '@/routes';

const MAX_ROWS = 25;
const MAX_COLUMNS = 12;
const encoder = new TextEncoder();

type Table = { headers: string[]; rows: string[][] };
type Evidence = Record<string, EnrichmentCellResult>;
type Selection = GridSelection;
type Candidate = { row: number; cells: EnrichmentCellResult[] };

function emptyTable(): Table {
    return {
        headers: ['Name', '', ''],
        rows: Array.from({ length: 3 }, () => ['', '', '']),
    };
}

function encodeCSV(records: string[][]) {
    return records
        .map((row) =>
            row.map((cell) => '"' + cell.replaceAll('"', '""') + '"').join(','),
        )
        .join('\n');
}

function populatedRows(rows: string[][]) {
    return rows.flatMap((row, index) =>
        row.some((cell) => cell.trim()) ? [index] : [],
    );
}

function usedColumns(table: Table, rows: number[]) {
    return table.headers.flatMap((header, index) =>
        header.trim() || rows.some((row) => table.rows[row][index].trim())
            ? [index]
            : [],
    );
}

function prepareTable(
    table: Table,
    identifier: number,
    scopedDiscovery = false,
) {
    const { headers, rows } = table;
    const columns = [
        identifier,
        ...headers
            .map((_, index) => index)
            .filter((index) => index !== identifier),
    ];
    const data = populatedRows(rows).map((index) => rows[index]);
    const names = columns.map((index) => headers[index].trim());

    const unnamed = headers.findIndex((name) => !name.trim());
    if (unnamed !== -1)
        throw new Error(
            `Name column ${unnamed + 1} or remove it before enriching.`,
        );
    if (
        names.some((name) => encoder.encode(name).length > 120) ||
        new Set(names.map((name) => name.toLowerCase())).size !== names.length
    )
        throw new Error('Give every column a unique name of up to 120 bytes.');
    if (
        !scopedDiscovery &&
        (!data.length || data.some((row) => !row[identifier].trim()))
    )
        throw new Error(
            'Enter an identifying value in every row you want to enrich.',
        );
    if (
        !rows.some((row) =>
            columns.slice(1).some((index) => !row[index].trim()),
        )
    )
        throw new Error(
            'Leave at least one cell blank in a column you want filled.',
        );

    const csv = encodeCSV([
        names,
        ...rows.map((row) => columns.map((index) => row[index])),
    ]);
    if (encoder.encode(csv).length > 32 * 1024)
        throw new Error('The table exceeds the 32 KB input limit.');
    return { csv, columns };
}

const personHeaders = ['name', 'person', 'full name', 'employee', 'contact'];

function suggestDiscoveryScope(
    table: Table,
    discovered: number[],
    kind?: DiscoveryScope['kind'],
): DiscoveryScope {
    const seeds = table.rows.filter((_, index) => !discovered.includes(index));
    const sharedValue = (
        headers: string[],
        normalize: (value: string) => string,
    ) => {
        const index = table.headers.findIndex((header) =>
            headers.includes(header.trim().toLowerCase()),
        );
        if (index === -1) return '';
        const values = [
            ...new Set(
                seeds
                    .map((row) => normalize(row[index].trim()))
                    .filter(Boolean),
            ),
        ];
        return values.length === 1 ? values[0] : '';
    };
    const shared = (...headers: string[]) =>
        sharedValue(headers, (value) => value);
    const company = shared(
        'company',
        'company name',
        'employer',
        'organization',
        'organisation',
    );
    const workDomain = sharedValue(
        ['work email', 'business email'],
        (value) => value.split('@')[1]?.toLowerCase() ?? '',
    );
    const domain =
        shared('company domain', 'employer domain', 'company website') ||
        (workDomain &&
        ![
            'gmail.com',
            'outlook.com',
            'hotmail.com',
            'yahoo.com',
            'icloud.com',
            'proton.me',
            'protonmail.com',
            'live.com',
        ].includes(workDomain)
            ? workDomain
            : '');
    if (kind === 'company' || (!kind && (company || domain)))
        return {
            kind: 'company',
            company,
            domain,
            location: shared('company location', 'location', 'city'),
        };
    return {
        kind: 'people',
        location: shared('person location', 'location', 'city'),
        role: shared('role', 'title', 'job title', 'position'),
        industry: shared('industry', 'sector'),
    };
}

function waitForEnrichment(
    runId: string,
    signal: AbortSignal,
    onRow: (row: number, cells?: EnrichmentCellResult[]) => void,
) {
    return new Promise<string>((resolve, reject) => {
        signal.throwIfAborted();
        const stream = new EventSource(runEvents(runId));
        stream.addEventListener('message', (message) => {
            const event = JSON.parse(message.data) as {
                kind?: string;
                call_id?: string;
                text?: string;
            };
            if (
                event.kind !== 'tool_result' ||
                !event.call_id ||
                !/^\d+$/.test(event.call_id)
            )
                return;
            const row = Number(event.call_id) - 1;
            let cells: EnrichmentCellResult[] | undefined;
            if (event.text?.startsWith('{')) {
                const payload = JSON.parse(event.text) as {
                    cells?: EnrichmentCellResult[];
                };
                if (Array.isArray(payload.cells)) cells = payload.cells;
            }
            onRow(row, cells);
        });
        const close = () => {
            stream.close();
            signal.removeEventListener('abort', abort);
        };
        const abort = () => {
            close();
            reject(signal.reason);
        };
        signal.addEventListener('abort', abort, { once: true });
        stream.addEventListener('end', () => {
            close();
            resolve('');
        });
        stream.addEventListener('error', (event) => {
            if (
                !(event instanceof MessageEvent) &&
                stream.readyState !== EventSource.CLOSED
            )
                return;
            close();
            const fallback = 'Could not finish enrichment.';
            if (!(event instanceof MessageEvent)) {
                reject(new Error(fallback));
                return;
            }
            try {
                resolve((JSON.parse(event.data) as string) || fallback);
            } catch {
                resolve(fallback);
            }
        });
    });
}

function SizeControl({
    label,
    count,
    min,
    max,
    disabled,
    onChange,
}: {
    label: 'row' | 'column';
    count: number;
    min: number;
    max: number;
    disabled: boolean;
    onChange: (count: number) => void;
}) {
    return (
        <div className="flex h-8 items-center rounded-lg bg-muted/55 px-1 text-xs">
            <Button
                type="button"
                variant="ghost"
                size="icon"
                className="size-7"
                aria-label={`Remove last ${label}`}
                disabled={disabled || count <= min}
                onClick={() => onChange(count - 1)}
            >
                <Minus className="size-3.5" />
            </Button>
            <span className="px-1 whitespace-nowrap tabular-nums">
                {count} {label}
                {count === 1 ? '' : 's'}
            </span>
            <Button
                type="button"
                variant="ghost"
                size="icon"
                className="size-7"
                aria-label={`Add ${label}`}
                disabled={disabled || count >= max}
                onClick={() => onChange(count + 1)}
            >
                <Plus className="size-3.5" />
            </Button>
        </div>
    );
}

const cellInput =
    'h-9 w-full min-w-0 bg-transparent px-2.5 text-foreground outline-none placeholder:text-muted-foreground focus:bg-background focus:ring-1 focus:ring-ring focus:ring-inset';

function EnrichingIndicator() {
    return (
        <LoaderCircle
            aria-hidden="true"
            className="pointer-events-none absolute top-1/2 right-2.5 size-3.5 -translate-y-1/2 text-muted-foreground motion-safe:animate-spin"
        />
    );
}

export function EnrichmentComposer({
    active,
    disabled,
    modePicker,
}: {
    active: boolean;
    disabled: boolean;
    modePicker: ReactNode;
}) {
    const [table, setTable] = useState(emptyTable);
    const [evidence, setEvidence] = useState<Evidence>({});
    const [identifier, setIdentifier] = useState(0);
    const [pasteOpen, setPasteOpen] = useState(false);
    const [pasteText, setPasteText] = useState('');
    const [importing, setImporting] = useState(false);
    const [error, setError] = useState('');
    const [status, setStatus] = useState('');
    const [running, setRunning] = useState<Selection>();
    const [finishedRows, setFinishedRows] = useState<number[]>([]);
    const [sheet, setSheet] = useState<SavedSheet>();
    const [scope, setScope] = useState('all');
    const [discovery, setDiscovery] = useState<DiscoveryScope | 'examples'>();
    const [candidates, setCandidates] = useState<Candidate[]>([]);
    const [rejectedRows, setRejectedRows] = useState<number[]>([]);
    const [discoveredRows, setDiscoveredRows] = useState<number[]>([]);
    const pending = useRef<AbortController>(null);
    const admission = useRef<{ payload: string; requestId: string }>(null);
    const grid = useRef<HTMLTableElement>(null);
    const reducedMotion = useReducedMotion();
    const locked = disabled || importing || !!running;
    useEffect(() => () => pending.current?.abort(), []);

    function updateTable(next: Table) {
        setTable(next);
        setError('');
        setStatus('');
    }

    function editHeader(column: number, value: string) {
        setEvidence((previous) =>
            Object.fromEntries(
                Object.entries(previous).map(([key, cell]) => [
                    key,
                    key.endsWith(`:${column}`) && cell.value
                        ? {
                              status: 'Review needed after column changed',
                              stale: true,
                          }
                        : cell,
                ]),
            ),
        );
        updateTable({
            ...table,
            headers: table.headers.map((header, index) =>
                index === column ? value : header,
            ),
        });
    }

    function editCell(row: number, column: number, value: string) {
        const identityChanged =
            column === identifier ||
            /^(company|employer|company domain|profile( url)?|linkedin( url)?|public bio|bio url)$/i.test(
                table.headers[column],
            );
        setEvidence((previous) => {
            const next = { ...previous };
            delete next[`${row}:${column}`];
            if (identityChanged) {
                for (const key of Object.keys(next)) {
                    if (key.startsWith(`${row}:`) && next[key].value) {
                        next[key] = {
                            status: 'Review needed after identity change',
                            stale: true,
                        };
                    }
                }
            }
            return next;
        });
        if (column === identifier) {
            if (!value.trim() && scope === `row:${row}`) setScope('all');
            setDiscoveredRows((rows) => rows.filter((index) => index !== row));
        }
        updateTable({
            ...table,
            rows: table.rows.map((cells, index) =>
                index === row
                    ? cells.map((cell, i) => (i === column ? value : cell))
                    : cells,
            ),
        });
    }

    const profileColumn = table.headers.findIndex((header) =>
        ['profile', 'profile url', 'public bio', 'bio url'].includes(
            header.trim().toLowerCase(),
        ),
    );
    const canChooseIdentity =
        !locked && (profileColumn >= 0 || table.headers.length < MAX_COLUMNS);

    function chooseIdentity(row: number, source: string) {
        if (!canChooseIdentity) return;
        const headers =
            profileColumn >= 0
                ? table.headers
                : [...table.headers, 'Public bio'];
        const column = profileColumn >= 0 ? profileColumn : headers.length - 1;
        const rows = table.rows.map((cells, index) =>
            headers.map((_, field) =>
                index === row && field === column
                    ? source
                    : (cells[field] ?? ''),
            ),
        );
        setEvidence((previous) => {
            const next = { ...previous };
            for (const key of Object.keys(next)) {
                if (key.startsWith(`${row}:`)) {
                    if (next[key].identity_options?.length) delete next[key];
                    else if (next[key].value)
                        next[key] = {
                            status: 'Review needed after identity change',
                            stale: true,
                        };
                }
            }
            delete next[`${row}:${column}`];
            return next;
        });
        updateTable({ headers, rows });
        setStatus(
            'Profile selected. Fill fields to verify the remaining details.',
        );
    }

    function resizeRows(count: number) {
        setScope('all');
        setDiscovery(undefined);
        setEvidence((previous) =>
            Object.fromEntries(
                Object.entries(previous).filter(
                    ([key]) => Number(key.split(':')[0]) < count,
                ),
            ),
        );
        setDiscoveredRows((rows) => rows.filter((index) => index < count));
        updateTable({
            ...table,
            rows: Array.from(
                { length: count },
                (_, row) => table.rows[row] ?? table.headers.map(() => ''),
            ),
        });
    }

    function resizeColumns(count: number) {
        setScope('all');
        setEvidence((previous) =>
            Object.fromEntries(
                Object.entries(previous).filter(
                    ([key]) => Number(key.split(':')[1]) < count,
                ),
            ),
        );
        updateTable({
            headers: Array.from(
                { length: count },
                (_, column) => table.headers[column] ?? '',
            ),
            rows: table.rows.map((row) =>
                Array.from({ length: count }, (_, column) => row[column] ?? ''),
            ),
        });
        if (identifier >= count) setIdentifier(0);
    }

    async function importTable() {
        setImporting(true);
        setError('');
        try {
            const response = await fetch(enrichmentPreview(), {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ text: pasteText }),
            });
            if (response.status === 400 || response.status === 413)
                throw new Error(
                    (await response.text()).trim() || 'Check the pasted table.',
                );
            if (!response.ok || response.redirected)
                throw new Error('Could not import the table.');
            updateTable((await response.json()) as Table);
            setDiscoveredRows([]);
            setEvidence({});
            setIdentifier(0);
            setScope('all');
            setPasteOpen(false);
            setPasteText('');
        } catch (cause) {
            setError(
                cause instanceof Error
                    ? cause.message
                    : 'Could not import the table.',
            );
        } finally {
            setImporting(false);
        }
    }

    function confirmCandidates() {
        const accepted = candidates.filter(
            ({ row }) => !rejectedRows.includes(row),
        );
        const nextEvidence = { ...evidence };
        const rows = table.rows.map((row) => [...row]);
        for (const candidate of accepted) {
            candidate.cells.forEach((cell, column) => {
                if (cell.value) rows[candidate.row][column] = cell.value;
                if (cell.source)
                    nextEvidence[`${candidate.row}:${column}`] = cell;
            });
        }
        setTable({ ...table, rows });
        setEvidence(nextEvidence);
        setDiscoveredRows([
            ...discoveredRows,
            ...accepted.map(({ row }) => row),
        ]);
        setStatus(
            `${accepted.length} ${accepted.length === 1 ? 'entity' : 'entities'} added. Fill missing fields to enrich them.`,
        );
        setCandidates([]);
    }

    function getDocument(): SheetDocument {
        return { table, identifier, evidence, discoveredRows };
    }

    function loadDocument(document: SheetDocument) {
        updateTable(document.table);
        setIdentifier(document.identifier);
        setEvidence(document.evidence ?? {});
        setDiscoveredRows(document.discoveredRows ?? []);
        setScope('all');
        setCandidates([]);
        setPasteOpen(false);
    }

    function applyRunResult(
        base: SheetDocument,
        rows: EnrichmentCellResult[][],
        columns: number[],
        mode: Selection['mode'],
        refresh = new Set<string>(),
    ) {
        if (mode === 'discover') {
            const found = rows.flatMap((cells, row) => {
                if (
                    base.table.rows[row].some((value) => value.trim()) ||
                    !cells[0]?.value
                )
                    return [];
                return [
                    {
                        row,
                        cells: base.table.headers.map(
                            (_, column) => cells[columns.indexOf(column)] ?? {},
                        ),
                    },
                ];
            });
            setRejectedRows(
                found
                    .filter(
                        ({ cells }) =>
                            cells[base.identifier]?.status ===
                            'Possible duplicate',
                    )
                    .map(({ row }) => row),
            );
            setCandidates(found);
            const unavailable = rows.find((row) =>
                [
                    'Discovery unavailable',
                    'Confirm the official company domain',
                ].includes(row[0]?.status ?? ''),
            )?.[0]?.status;
            if (unavailable === 'Discovery unavailable')
                setError('Tavily could not complete discovery.');
            else if (unavailable)
                setError(
                    'Enter the official company domain in Discovery scope and try again.',
                );
            else if (!found.length)
                setStatus('No additional matching entities were verified.');
            return;
        }
        const nextRows = base.table.rows.map((row) => [...row]);
        const nextEvidence = { ...base.evidence };
        let filled = 0;
        let unresolved = 0;
        let discovered = 0;
        const nextDiscovered = [...base.discoveredRows];
        let emptyRows = 0;
        let discoveryUnavailable = false;
        rows.forEach((row, i) => {
            row.forEach((cell, j) => {
                const target = nextRows[i];
                const column = columns[j];
                if (target[column].trim() && !refresh.has(`${i}:${column}`))
                    return;
                if (cell.source || cell.status)
                    nextEvidence[`${i}:${column}`] = {
                        ...cell,
                        stale: refresh.has(`${i}:${column}`) && !cell.value,
                    };
                if (cell.value) {
                    target[column] = cell.value;
                    if (column === base.identifier) {
                        discovered++;
                        nextDiscovered.push(i);
                    } else filled++;
                } else if (cell.status) {
                    if (column === base.identifier) {
                        if (cell.status === 'Discovery unavailable') {
                            discoveryUnavailable = true;
                        } else {
                            emptyRows++;
                        }
                    } else unresolved++;
                }
            });
        });
        setTable({ ...base.table, rows: nextRows });
        setEvidence(nextEvidence);
        setDiscoveredRows(nextDiscovered);
        if (discoveryUnavailable) {
            setError(
                'Tavily could not complete discovery. Any completed cells are still in the table.',
            );
        }
        setStatus(
            [
                discovered
                    ? `${discovered} ${discovered === 1 ? 'entity' : 'entities'} found.`
                    : '',
                `${filled} ${filled === 1 ? 'cell' : 'cells'} filled.`,
                unresolved
                    ? `${unresolved} ${unresolved === 1 ? 'cell needs' : 'cells need'} review or evidence.`
                    : '',
                emptyRows
                    ? `${emptyRows} ${emptyRows === 1 ? 'row remains' : 'rows remain'} empty without a verified match.`
                    : '',
            ]
                .filter(Boolean)
                .join(' '),
        );
    }

    function streamResults(
        runId: string,
        signal: AbortSignal,
        base: SheetDocument,
        columns: number[],
        refresh = new Set<string>(),
    ) {
        return waitForEnrichment(runId, signal, (row, cells) => {
            if (!base.table.rows[row]) return;
            setFinishedRows((previous) =>
                previous.includes(row) ? previous : [...previous, row],
            );
            if (!cells || cells.length !== columns.length) return;
            const applies = (column: number) =>
                !base.table.rows[row][column].trim() ||
                refresh.has(`${row}:${column}`);
            setTable((current) => ({
                ...current,
                rows: current.rows.map((values, index) =>
                    index !== row
                        ? values
                        : values.map((value, column) =>
                              applies(column)
                                  ? cells[columns.indexOf(column)]?.value ||
                                    value
                                  : value,
                          ),
                ),
            }));
            setEvidence((previous) => {
                const next = { ...previous };
                cells.forEach((cell, index) => {
                    const column = columns[index];
                    if (applies(column) && (cell.source || cell.status)) {
                        next[`${row}:${column}`] = {
                            ...cell,
                            stale:
                                refresh.has(`${row}:${column}`) && !cell.value,
                        };
                    }
                });
                return next;
            });
        });
    }

    async function reopenJob(job: EnrichmentJob) {
        if (pending.current) return;
        const columns =
            job.column_order ?? job.table.headers.map((_, index) => index);
        const displayOrder = columns.map((_, index) => columns.indexOf(index));
        const base: SheetDocument = {
            table: {
                headers: displayOrder.map((index) => job.table.headers[index]),
                rows: job.table.rows.map((row) =>
                    displayOrder.map((index) => row[index]),
                ),
            },
            identifier: columns[0],
            evidence: {},
            discoveredRows: job.discovered_rows ?? [],
        };
        loadDocument(base);
        setSheet(undefined);
        const controller = new AbortController();
        const { signal } = controller;
        pending.current = controller;
        setFinishedRows([]);
        const selection = job.selection ?? { mode: 'fill' };
        setRunning({
            ...selection,
            column:
                selection.column === undefined
                    ? undefined
                    : columns[selection.column],
        });
        try {
            if (job.status !== 'succeeded') {
                const failure = await streamResults(
                    job.id,
                    signal,
                    base,
                    columns,
                );
                if (failure) throw new Error(failure);
            }
            const { rows } = await fetchEnrichmentJSON<{
                rows: EnrichmentCellResult[][];
            }>(enrichmentResult(job.id), { signal });
            applyRunResult(base, rows, columns, selection.mode);
        } catch (cause) {
            if (!signal.aborted)
                setError(
                    cause instanceof Error
                        ? cause.message
                        : 'Could not reopen the run.',
                );
        } finally {
            pending.current = null;
            if (!signal.aborted) setRunning(undefined);
        }
    }

    async function submitTable(
        mode: Selection['mode'],
        discoveryScope?: DiscoveryScope,
    ) {
        if (pending.current) return;
        const controller = new AbortController();
        const { signal } = controller;
        pending.current = controller;
        setFinishedRows([]);
        setError('');
        setStatus('');
        try {
            const selection: Selection = { mode, discovery: discoveryScope };
            if (mode === 'fill' && scope.startsWith('row:'))
                selection.row = Number(scope.slice(4));
            const targetColumn =
                mode === 'fill' && scope.startsWith('column:')
                    ? Number(scope.slice(7))
                    : undefined;
            const refresh = new Set<string>();
            const requestTable = {
                ...table,
                rows: table.rows.map((cells, row) =>
                    cells.map((value, column) => {
                        const key = `${row}:${column}`;
                        if (
                            mode !== 'fill' ||
                            scope === 'all' ||
                            column === identifier ||
                            (selection.row !== undefined &&
                                row !== selection.row) ||
                            (targetColumn !== undefined &&
                                column !== targetColumn) ||
                            (!evidence[key]?.source && !evidence[key]?.stale)
                        )
                            return value;
                        refresh.add(key);
                        return '';
                    }),
                ),
            };
            const { csv, columns } = prepareTable(
                requestTable,
                identifier,
                !!discoveryScope,
            );
            if (targetColumn !== undefined)
                selection.column = columns.indexOf(targetColumn);
            const payload = {
                prompt: csv,
                column_order: columns,
                discovered_rows: discoveredRows,
                selection,
            };
            const fingerprint = JSON.stringify(payload);
            if (admission.current?.payload !== fingerprint) {
                admission.current = {
                    payload: fingerprint,
                    requestId: crypto.randomUUID(),
                };
            }
            setRunning({ ...selection, column: targetColumn });
            setPasteOpen(false);
            const response = await fetch(startEnrichment(), {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({
                    ...payload,
                    request_id: admission.current.requestId,
                }),
                signal,
            });
            if (!response.ok || response.redirected) {
                const message =
                    response.status < 500 && !response.redirected
                        ? (await response.text()).trim()
                        : '';
                throw new Error(message || 'Could not start enrichment.');
            }
            const receipt = (await response.json()) as { id: string };
            const failure = await streamResults(
                receipt.id,
                signal,
                getDocument(),
                columns,
                refresh,
            );
            if (failure) {
                admission.current = null;
                throw new Error(failure);
            }
            const result = await fetch(enrichmentResult(receipt.id), {
                signal,
            });
            if (!result.ok || result.redirected)
                throw new Error('Could not load the enriched table.');
            const { rows } = (await result.json()) as {
                rows: EnrichmentCellResult[][];
            };
            admission.current = null;
            applyRunResult(getDocument(), rows, columns, mode, refresh);
        } catch (cause) {
            if (!signal.aborted) {
                setError(
                    cause instanceof Error
                        ? cause.message
                        : 'Could not enrich the table.',
                );
            }
        } finally {
            pending.current = null;
            if (!signal.aborted) setRunning(undefined);
        }
    }

    function cellPending(row: number, column: number, value: string) {
        if (!running || finishedRows.includes(row) || value.trim())
            return false;
        if (running.mode === 'discover')
            return (
                column === identifier &&
                table.rows[row].every((cell) => !cell.trim())
            );
        return (
            column !== identifier &&
            !!table.rows[row][identifier].trim() &&
            (running.row === undefined || row === running.row) &&
            (running.column === undefined || column === running.column)
        );
    }

    function exportTable(withSources = false) {
        const indexes = populatedRows(table.rows);
        const columns = usedColumns(table, indexes);
        const records = [
            columns.flatMap((column) =>
                withSources
                    ? [table.headers[column], table.headers[column] + ' source']
                    : [table.headers[column]],
            ),
            ...indexes.map((row) =>
                columns.flatMap((column) =>
                    withSources
                        ? [
                              table.rows[row][column],
                              evidence[`${row}:${column}`]?.source ?? '',
                          ]
                        : [table.rows[row][column]],
                ),
            ),
        ];
        // Quote every field and neutralize formula prefixes before opening in a spreadsheet.
        const csv = encodeCSV(
            records.map((row) =>
                row.map((value) =>
                    /^[=+\-@＝＋－＠]/u.test(value.trimStart())
                        ? "'" + value
                        : value,
                ),
            ),
        );
        const url = URL.createObjectURL(
            new Blob([csv], { type: 'text/csv;charset=utf-8' }),
        );
        const link = document.createElement('a');
        link.href = url;
        link.download = withSources
            ? 'enrichment-with-sources.csv'
            : 'enrichment.csv';
        link.click();
        setTimeout(() => URL.revokeObjectURL(url), 1000);
    }

    if (!active) return null;

    return (
        <motion.section
            aria-label="Enrichment composer"
            initial={reducedMotion ? false : { opacity: 0, y: 8 }}
            animate={{ opacity: 1, y: 0 }}
            transition={{ duration: 0.2 }}
            className="space-y-2.5 rounded-2xl bg-card/95 p-3 shadow-[0_8px_28px_rgb(0_0_0_/_0.22)] ring-1 ring-foreground/8 backdrop-blur-2xl ring-inset dark:bg-neutral-900/95"
        >
            <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1">
                <p className="text-xs text-muted-foreground">
                    Name each column and enter an example. Empty rows find
                    entities with evidence of a match to your examples.
                </p>
                <EnrichmentLibrary
                    current={sheet}
                    disabled={locked}
                    getDocument={getDocument}
                    onSaved={setSheet}
                    onOpenSheet={(saved) => {
                        if (saved.document) {
                            loadDocument(saved.document);
                            setSheet(saved);
                        }
                    }}
                    onOpenJob={(job) => void reopenJob(job)}
                />
                <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    className="h-8 gap-1.5 text-xs"
                    aria-expanded={pasteOpen}
                    disabled={locked}
                    onClick={() => {
                        setPasteOpen(!pasteOpen);
                        setError('');
                    }}
                >
                    <ClipboardPaste className="size-3.5" />
                    Import CSV or TSV
                </Button>
            </div>
            {pasteOpen && (
                <div className="flex flex-wrap items-end gap-2 rounded-lg bg-muted/45 p-2">
                    <label className="min-w-40 flex-1 text-xs text-muted-foreground">
                        Paste data with headers to replace the current table
                        <textarea
                            className="mt-1 block max-h-28 min-h-12 w-full resize-y rounded-md border bg-background p-2 font-mono text-xs text-foreground"
                            rows={2}
                            value={pasteText}
                            disabled={locked}
                            onChange={(event) =>
                                setPasteText(event.target.value)
                            }
                        />
                    </label>
                    <Button
                        type="button"
                        variant="secondary"
                        size="sm"
                        disabled={locked || !pasteText.trim()}
                        onClick={() => void importTable()}
                    >
                        {importing ? 'Importing…' : 'Replace table'}
                    </Button>
                </div>
            )}
            <div
                role="region"
                aria-label="Editable enrichment table"
                aria-busy={!!running}
                tabIndex={0}
                className="max-h-[min(36dvh,16rem)] overflow-auto rounded-lg border border-border/80 focus-visible:outline-2 focus-visible:outline-ring"
            >
                <table
                    ref={grid}
                    style={{
                        minWidth: `${2.25 + table.headers.length * 7.5}rem`,
                    }}
                    className="w-full table-fixed border-separate border-spacing-0 text-left text-sm"
                >
                    <thead className="sticky top-0 z-10 bg-muted">
                        <tr>
                            <th
                                scope="col"
                                className="w-9 border-b border-border/80"
                            >
                                <span className="sr-only">Row</span>
                            </th>
                            {table.headers.map((name, column) => (
                                <th
                                    key={column}
                                    scope="col"
                                    className="border-b border-l border-border/80"
                                >
                                    <input
                                        aria-label={`Column ${column + 1} name`}
                                        className={`${cellInput} font-medium`}
                                        value={name}
                                        placeholder={`Column ${column + 1}`}
                                        disabled={locked}
                                        onChange={(event) =>
                                            editHeader(
                                                column,
                                                event.target.value,
                                            )
                                        }
                                    />
                                </th>
                            ))}
                        </tr>
                    </thead>
                    <tbody>
                        {table.rows.map((row, rowIndex) => (
                            <tr
                                key={rowIndex}
                                className="not-last:[&>*]:border-b"
                            >
                                <th
                                    scope="row"
                                    className="bg-muted/45 text-center text-xs font-normal text-muted-foreground tabular-nums"
                                >
                                    {rowIndex + 1}
                                </th>
                                {row.map((value, column) => (
                                    <td
                                        key={column}
                                        className="relative border-l border-border/80"
                                        aria-busy={cellPending(
                                            rowIndex,
                                            column,
                                            value,
                                        )}
                                    >
                                        <input
                                            aria-label={`Row ${rowIndex + 1}, ${table.headers[column].trim() || `column ${column + 1}`}`}
                                            className={`${cellInput} ${evidence[`${rowIndex}:${column}`] ? 'pr-9' : ''}`}
                                            value={value}
                                            title={value || undefined}
                                            placeholder={
                                                !running &&
                                                rowIndex === 0 &&
                                                column === identifier
                                                    ? 'Identifying value'
                                                    : undefined
                                            }
                                            disabled={locked}
                                            data-cell={`${rowIndex}:${column}`}
                                            onChange={(event) =>
                                                editCell(
                                                    rowIndex,
                                                    column,
                                                    event.target.value,
                                                )
                                            }
                                            onKeyDown={(event) => {
                                                if (
                                                    event.key !== 'Enter' ||
                                                    event.nativeEvent
                                                        .isComposing
                                                )
                                                    return;
                                                event.preventDefault();
                                                const next =
                                                    rowIndex +
                                                    (event.shiftKey ? -1 : 1);
                                                grid.current
                                                    ?.querySelector<HTMLInputElement>(
                                                        `[data-cell="${next}:${column}"]`,
                                                    )
                                                    ?.focus();
                                            }}
                                        />
                                        {!running &&
                                            evidence[
                                                `${rowIndex}:${column}`
                                            ] && (
                                                <CellEvidence
                                                    cell={
                                                        evidence[
                                                            `${rowIndex}:${column}`
                                                        ]
                                                    }
                                                    label={`Row ${rowIndex + 1}, ${table.headers[column]}`}
                                                    onChooseIdentity={
                                                        canChooseIdentity
                                                            ? (source) =>
                                                                  chooseIdentity(
                                                                      rowIndex,
                                                                      source,
                                                                  )
                                                            : undefined
                                                    }
                                                />
                                            )}
                                        {cellPending(
                                            rowIndex,
                                            column,
                                            value,
                                        ) && <EnrichingIndicator />}
                                    </td>
                                ))}
                            </tr>
                        ))}
                    </tbody>
                </table>
            </div>
            {error && (
                <p role="alert" className="px-1 text-xs text-destructive">
                    {error}
                </p>
            )}
            <p
                role="status"
                className="px-1 text-xs text-muted-foreground empty:hidden"
            >
                {running?.mode === 'discover'
                    ? 'Finding additional entities…'
                    : running
                      ? `Researching selected fields…${finishedRows.length ? ` ${finishedRows.length} ${finishedRows.length === 1 ? 'row' : 'rows'} checked.` : ''}`
                      : status}
            </p>
            <div className="flex flex-wrap items-center gap-2">
                <SizeControl
                    label="row"
                    count={table.rows.length}
                    min={1}
                    max={MAX_ROWS}
                    disabled={locked}
                    onChange={resizeRows}
                />
                <SizeControl
                    label="column"
                    count={table.headers.length}
                    min={2}
                    max={MAX_COLUMNS}
                    disabled={locked}
                    onChange={resizeColumns}
                />
                <label className="flex min-w-0 items-center gap-1.5 pl-1 text-xs text-muted-foreground">
                    Match by
                    <select
                        className="h-8 max-w-32 rounded-md bg-muted/55 px-1.5 text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                        value={identifier}
                        disabled={locked}
                        onChange={(event) => {
                            setIdentifier(Number(event.target.value));
                            setScope('all');
                            setError('');
                        }}
                    >
                        {table.headers.map((name, index) => (
                            <option key={index} value={index}>
                                {name.trim() || `Column ${index + 1}`}
                            </option>
                        ))}
                    </select>
                </label>
                <label className="flex items-center gap-1.5 text-xs text-muted-foreground">
                    Fill scope
                    <select
                        className="h-8 max-w-32 rounded-md bg-muted/55 px-1.5 text-foreground"
                        value={scope}
                        disabled={locked}
                        onChange={(event) => setScope(event.target.value)}
                    >
                        <option value="all">All blank fields</option>
                        {table.rows.map(
                            (row, index) =>
                                row[identifier].trim() && (
                                    <option key={index} value={`row:${index}`}>
                                        Row {index + 1}
                                    </option>
                                ),
                        )}
                        {table.headers.map(
                            (header, index) =>
                                index !== identifier &&
                                header.trim() && (
                                    <option
                                        key={index}
                                        value={`column:${index}`}
                                    >
                                        {header}
                                    </option>
                                ),
                        )}
                    </select>
                </label>
                <div className="ml-auto flex flex-wrap items-center justify-end gap-1.5">
                    {modePicker}
                    <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        disabled={
                            locked ||
                            !table.rows.some((row) =>
                                row.some((value) => value.trim()),
                            )
                        }
                        onClick={() => exportTable()}
                    >
                        <Download className="size-3.5" />
                        Export CSV
                    </Button>
                    {Object.values(evidence).some((cell) => cell.source) && (
                        <Button
                            type="button"
                            size="sm"
                            variant="ghost"
                            disabled={locked}
                            onClick={() => exportTable(true)}
                        >
                            Export CSV with sources
                        </Button>
                    )}
                    <Button
                        type="button"
                        size="sm"
                        variant="secondary"
                        disabled={
                            locked ||
                            table.rows.every((row) =>
                                row.some((value) => value.trim()),
                            )
                        }
                        onClick={() => {
                            if (
                                personHeaders.includes(
                                    table.headers[identifier]
                                        .trim()
                                        .toLowerCase(),
                                )
                            ) {
                                setDiscovery(
                                    suggestDiscoveryScope(
                                        table,
                                        discoveredRows,
                                    ),
                                );
                            } else {
                                void submitTable('discover');
                            }
                        }}
                    >
                        Find similar entities
                    </Button>
                    <Button
                        type="button"
                        size="sm"
                        disabled={locked}
                        onClick={() => void submitTable('fill')}
                    >
                        Fill fields
                    </Button>
                </div>
            </div>
            <Dialog
                open={discovery !== undefined}
                onOpenChange={(open) => {
                    if (!open) setDiscovery(undefined);
                }}
            >
                <DialogContent>
                    <DialogTitle>Discovery scope</DialogTitle>
                    <DialogDescription>
                        Choose what should connect the people or entities found.
                    </DialogDescription>
                    {discovery && (
                        <form
                            className="grid gap-3"
                            onSubmit={(event) => {
                                event.preventDefault();
                                const selected =
                                    discovery === 'examples'
                                        ? undefined
                                        : { kind: discovery.kind };
                                if (selected && discovery !== 'examples') {
                                    Object.assign(
                                        selected,
                                        Object.fromEntries(
                                            Object.entries(discovery).map(
                                                ([key, value]) => [
                                                    key,
                                                    value?.trim(),
                                                ],
                                            ),
                                        ),
                                    );
                                }
                                setDiscovery(undefined);
                                void submitTable('discover', selected);
                            }}
                        >
                            <label className="grid gap-1 text-sm">
                                Find
                                <select
                                    className="rounded-md border bg-background p-2"
                                    value={
                                        discovery === 'examples'
                                            ? 'examples'
                                            : discovery.kind
                                    }
                                    onChange={(event) => {
                                        const kind = event.target.value;
                                        setDiscovery(
                                            kind === 'company' ||
                                                kind === 'people'
                                                ? suggestDiscoveryScope(
                                                      table,
                                                      discoveredRows,
                                                      kind,
                                                  )
                                                : 'examples',
                                        );
                                    }}
                                >
                                    <option value="company">
                                        People at a company
                                    </option>
                                    <option value="people">
                                        People matching criteria
                                    </option>
                                    <option value="examples">
                                        Other entities like my examples
                                    </option>
                                </select>
                            </label>
                            {discovery !== 'examples' &&
                                (discovery.kind === 'company'
                                    ? [
                                          ['company', 'Company'],
                                          ['domain', 'Official domain'],
                                          ['location', 'Company location'],
                                      ]
                                    : [
                                          ['role', 'Role'],
                                          ['industry', 'Industry'],
                                          ['location', 'Location'],
                                      ]
                                ).map(([field, label]) => {
                                    const key = field as Exclude<
                                        keyof DiscoveryScope,
                                        'kind'
                                    >;
                                    return (
                                        <label
                                            key={field}
                                            className="grid gap-1 text-sm"
                                        >
                                            {label}
                                            <input
                                                className="rounded-md border bg-background p-2"
                                                maxLength={100}
                                                value={discovery[key] ?? ''}
                                                onChange={(event) =>
                                                    setDiscovery({
                                                        ...discovery,
                                                        [key]: event.target
                                                            .value,
                                                    })
                                                }
                                            />
                                        </label>
                                    );
                                })}
                            <Button
                                type="submit"
                                disabled={
                                    discovery !== 'examples' &&
                                    !(discovery.kind === 'company'
                                        ? discovery.company?.trim() ||
                                          discovery.domain?.trim()
                                        : discovery.role?.trim() ||
                                          discovery.industry?.trim() ||
                                          discovery.location?.trim())
                                }
                            >
                                Start discovery
                            </Button>
                        </form>
                    )}
                </DialogContent>
            </Dialog>
            <Dialog
                open={candidates.length > 0}
                onOpenChange={(open) => {
                    if (!open) setCandidates([]);
                }}
            >
                <DialogContent>
                    <DialogTitle>Review discovered entities</DialogTitle>
                    <DialogDescription>
                        Choose which matches to add to your sheet.
                    </DialogDescription>
                    <div className="max-h-64 space-y-2 overflow-y-auto">
                        {candidates.map(({ row, cells }) => (
                            <div
                                key={row}
                                className="flex items-center justify-between gap-2 text-sm"
                            >
                                <label className="flex items-center gap-2">
                                    <input
                                        type="checkbox"
                                        checked={!rejectedRows.includes(row)}
                                        onChange={(event) =>
                                            setRejectedRows((previous) =>
                                                event.target.checked
                                                    ? previous.filter(
                                                          (index) =>
                                                              index !== row,
                                                      )
                                                    : [...previous, row],
                                            )
                                        }
                                    />
                                    <span>
                                        {cells[identifier]?.value}
                                        {cells[identifier]?.status && (
                                            <span className="block text-xs text-amber-700 dark:text-amber-300">
                                                {cells[identifier]?.status}
                                            </span>
                                        )}
                                        {cells[identifier]?.excerpt && (
                                            <span className="block text-xs text-muted-foreground">
                                                {cells[identifier].excerpt}
                                            </span>
                                        )}
                                    </span>
                                </label>
                                {/^https?:\/\//i.test(
                                    cells[identifier]?.source ?? '',
                                ) && (
                                    <a
                                        className="underline underline-offset-4"
                                        href={cells[identifier].source}
                                        target="_blank"
                                        rel="noreferrer noopener"
                                    >
                                        Source
                                    </a>
                                )}
                            </div>
                        ))}
                    </div>
                    <Button
                        type="button"
                        disabled={candidates.length === rejectedRows.length}
                        onClick={confirmCandidates}
                    >
                        Add selected
                    </Button>
                </DialogContent>
            </Dialog>
        </motion.section>
    );
}
