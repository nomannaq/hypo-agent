import { useEffect, useState } from 'react';
import { Button } from '@/components/ui/button';
import {
    Dialog,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { enrichmentPreview } from '@/routes';

type Table = { headers: string[]; rows: string[][] };

export function EnrichmentPreview({
    text,
    onClose,
    onConfirm,
}: {
    text: string;
    onClose: () => void;
    onConfirm: (csv: string) => void;
}) {
    const [trigger] = useState(() => document.activeElement);
    const [table, setTable] = useState<Table>();
    const [identifier, setIdentifier] = useState(0);
    const [error, setError] = useState('');

    useEffect(() => {
        const controller = new AbortController();
        async function load() {
            try {
                const response = await fetch(enrichmentPreview(), {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify({ text }),
                    signal: controller.signal,
                });
                if (response.status === 400) {
                    setError((await response.text()).trim());
                } else if (response.ok && !response.redirected) {
                    setTable((await response.json()) as Table);
                } else {
                    setError('Could not open the table preview.');
                }
            } catch {
                if (!controller.signal.aborted) {
                    setError('Could not open the table preview.');
                }
            }
        }
        void load();
        return () => controller.abort();
    }, [text]);

    function confirm() {
        if (!table) return;
        const headers = table.headers.map((value) => value.trim());
        if (
            headers.some(
                (value) =>
                    !value || new TextEncoder().encode(value).length > 120,
            ) ||
            new Set(headers.map((value) => value.toLowerCase())).size !==
                headers.length
        ) {
            setError(
                'Enter a different, nonempty name for every column (up to 120 bytes).',
            );
            return;
        }
        if (table.rows.some((row) => !row[identifier]?.trim())) {
            setError('Enter an identifier in every row.');
            return;
        }
        if (
            !table.rows.some((row) =>
                row.some((cell, index) => index !== identifier && !cell.trim()),
            )
        ) {
            setError('Leave at least one target cell blank.');
            return;
        }
        const csv = [headers, ...table.rows]
            .map((row) =>
                [
                    row[identifier],
                    ...row.filter((_, index) => index !== identifier),
                ]
                    .map((value) => '"' + value.replaceAll('"', '""') + '"')
                    .join(','),
            )
            .join('\n');
        if (new TextEncoder().encode(csv).length > 32 * 1024) {
            setError('The table exceeds the 32 KB input limit.');
            return;
        }
        onConfirm(csv);
    }

    return (
        <Dialog
            open
            onOpenChange={(open) => {
                if (!open) onClose();
            }}
        >
            <DialogContent
                className="max-h-[90dvh] overflow-y-auto sm:max-w-4xl"
                onCloseAutoFocus={(event) => {
                    if (trigger instanceof HTMLElement && trigger.isConnected) {
                        event.preventDefault();
                        trigger.focus();
                    }
                }}
            >
                <DialogTitle>Preview enrichment</DialogTitle>
                <DialogDescription>
                    Choose the identifying column. Blank cells in the other
                    columns are sent to Tavily for public web research, with the
                    row values as context.
                </DialogDescription>
                {table ? (
                    <>
                        <label className="flex flex-wrap items-center gap-2 text-sm">
                            Identifying column
                            <select
                                className="max-w-full rounded-md border bg-background px-2 py-1.5"
                                value={identifier}
                                onChange={(event) =>
                                    setIdentifier(Number(event.target.value))
                                }
                            >
                                {table.headers.map((value, index) => (
                                    <option key={index} value={index}>
                                        {value || `Column ${index + 1}`}
                                    </option>
                                ))}
                            </select>
                        </label>
                        <div
                            className="min-w-0 overflow-x-auto rounded-md border"
                            tabIndex={0}
                            role="region"
                            aria-label="Editable enrichment table"
                        >
                            <table className="w-full border-collapse text-left text-sm">
                                <thead className="bg-muted/70">
                                    <tr>
                                        {table.headers.map((value, column) => (
                                            <th
                                                key={column}
                                                scope="col"
                                                className="min-w-36 p-1.5"
                                            >
                                                <Input
                                                    aria-label={`Column ${column + 1} name`}
                                                    value={value}
                                                    onChange={(event) => {
                                                        const value =
                                                            event.target.value;
                                                        setTable({
                                                            ...table,
                                                            headers:
                                                                table.headers.map(
                                                                    (
                                                                        header,
                                                                        index,
                                                                    ) =>
                                                                        index ===
                                                                        column
                                                                            ? value
                                                                            : header,
                                                                ),
                                                        });
                                                    }}
                                                />
                                            </th>
                                        ))}
                                    </tr>
                                </thead>
                                <tbody>
                                    {table.rows.map((row, rowIndex) => (
                                        <tr key={rowIndex} className="border-t">
                                            {row.map((value, column) => (
                                                <td
                                                    key={column}
                                                    className="p-1.5"
                                                >
                                                    <Input
                                                        aria-label={`Row ${rowIndex + 1}, ${table.headers[column] || `column ${column + 1}`}`}
                                                        value={value}
                                                        placeholder={
                                                            column ===
                                                            identifier
                                                                ? 'Identifier'
                                                                : 'Research'
                                                        }
                                                        onChange={(event) => {
                                                            const value =
                                                                event.target
                                                                    .value;
                                                            setTable({
                                                                ...table,
                                                                rows: table.rows.map(
                                                                    (
                                                                        cells,
                                                                        index,
                                                                    ) =>
                                                                        index ===
                                                                        rowIndex
                                                                            ? cells.map(
                                                                                  (
                                                                                      cell,
                                                                                      index,
                                                                                  ) =>
                                                                                      index ===
                                                                                      column
                                                                                          ? value
                                                                                          : cell,
                                                                              )
                                                                            : cells,
                                                                ),
                                                            });
                                                        }}
                                                    />
                                                </td>
                                            ))}
                                        </tr>
                                    ))}
                                </tbody>
                            </table>
                        </div>
                    </>
                ) : (
                    !error && (
                        <p
                            role="status"
                            className="text-sm text-muted-foreground"
                        >
                            Reading the pasted table…
                        </p>
                    )
                )}
                {error && (
                    <p role="alert" className="text-sm text-destructive">
                        {error}
                    </p>
                )}
                <DialogFooter>
                    <Button type="button" variant="outline" onClick={onClose}>
                        Back
                    </Button>
                    <Button type="button" disabled={!table} onClick={confirm}>
                        Enrich table
                    </Button>
                </DialogFooter>
            </DialogContent>
        </Dialog>
    );
}
