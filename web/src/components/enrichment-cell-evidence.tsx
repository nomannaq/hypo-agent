import { Info } from 'lucide-react';
import { Button } from '@/components/ui/button';
import {
    Dialog,
    DialogContent,
    DialogDescription,
    DialogTitle,
    DialogTrigger,
} from '@/components/ui/dialog';

export type EnrichmentCellResult = {
    value?: string;
    status?: string;
    stale?: boolean;
    source?: string;
    provider?: string;
    excerpt?: string;
    checked_at?: string;
    year?: number;
    currency?: string;
    pay_type?: string;
};

export function CellEvidence({
    cell,
    label,
}: {
    cell: EnrichmentCellResult;
    label: string;
}) {
    return (
        <Dialog>
            <DialogTrigger asChild>
                <Button
                    type="button"
                    size="icon"
                    variant="ghost"
                    className="absolute top-1/2 right-1.5 size-7 -translate-y-1/2 text-muted-foreground"
                    aria-label={`Evidence for ${label}`}
                >
                    <Info className="size-3.5" aria-hidden="true" />
                </Button>
            </DialogTrigger>
            <DialogContent>
                <DialogTitle>{label}</DialogTitle>
                <DialogDescription>
                    {cell.status || cell.value || 'Source evidence'}
                </DialogDescription>
                {cell.excerpt && (
                    <blockquote className="border-l-2 border-border pl-3 text-sm">
                        {cell.excerpt}
                    </blockquote>
                )}
                {(cell.year || cell.currency || cell.pay_type) && (
                    <p className="text-sm text-muted-foreground">
                        {[cell.year, cell.currency, cell.pay_type]
                            .filter(Boolean)
                            .join(' · ')}
                    </p>
                )}
                {cell.provider && (
                    <p className="text-xs text-muted-foreground">
                        {cell.provider}
                    </p>
                )}
                {cell.checked_at && (
                    <p className="text-xs text-muted-foreground">
                        Checked {cell.checked_at}
                    </p>
                )}
                {cell.source && /^https?:\/\//i.test(cell.source) && (
                    <a
                        href={cell.source}
                        target="_blank"
                        rel="noreferrer noopener"
                        className="w-fit text-sm underline underline-offset-4"
                    >
                        Open source
                    </a>
                )}
            </DialogContent>
        </Dialog>
    );
}
