import { useEffect, useState } from 'react';
import { Button } from '@/components/ui/button';
import { enrichmentResult } from '@/routes';

export function EnrichmentResultActions({
    runId,
    onRetry,
}: {
    runId: string;
    onRetry?: () => boolean;
}) {
    const [info, setInfo] = useState<{ retryable: boolean }>();
    const url = enrichmentResult(runId);
    useEffect(() => {
        const controller = new AbortController();
        void fetch(url, { signal: controller.signal })
            .then(async (response) => {
                if (response.ok && !response.redirected) {
                    setInfo((await response.json()) as { retryable: boolean });
                }
            })
            .catch(() => undefined);
        return () => controller.abort();
    }, [url]);

    if (!info) return null;
    return (
        <div className="mt-3 flex flex-wrap gap-2">
            <Button size="sm" variant="outline" asChild>
                <a href={url + '.csv'} download>
                    Download CSV
                </a>
            </Button>
            {info.retryable && onRetry && (
                <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    onClick={() => {
                        if (onRetry()) setInfo({ retryable: false });
                    }}
                >
                    Retry failed rows
                </Button>
            )}
        </div>
    );
}
