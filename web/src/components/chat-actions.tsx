import { router } from '@inertiajs/react';
import { Ellipsis } from 'lucide-react';
import { type FormEvent, useRef, useState } from 'react';
import { useAnimatedSidebar } from '@/components/motion/animated-sidebar';
import { Button } from '@/components/ui/button';
import {
    Dialog,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogTitle,
} from '@/components/ui/dialog';
import {
    DropdownMenu,
    DropdownMenuContent,
    DropdownMenuItem,
    DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { Input } from '@/components/ui/input';
import { conversationAPI, newAgentChat } from '@/routes';

export default function ChatActions({
    id,
    title,
    selected,
}: {
    id: string;
    title: string;
    selected: boolean;
}) {
    const { isMobile, setOpenMobile } = useAnimatedSidebar();
    const trigger = useRef<HTMLButtonElement>(null);
    const [action, setAction] = useState<'rename' | 'delete'>();
    const [draft, setDraft] = useState('');
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');

    function open(next: 'rename' | 'delete') {
        setDraft(title);
        setError('');
        setAction(next);
    }

    async function submit(event: FormEvent<HTMLFormElement>) {
        event.preventDefault();
        if (busy || !action) return;
        const rename = action === 'rename';
        setBusy(true);
        setError('');
        try {
            const response = await fetch(conversationAPI(id), {
                method: rename ? 'PATCH' : 'DELETE',
                headers: rename
                    ? { 'Content-Type': 'application/json' }
                    : undefined,
                body: rename
                    ? JSON.stringify({ title: draft.trim() })
                    : undefined,
            });
            if (response.status !== 204) {
                setError(
                    response.status === 400 || response.status === 409
                        ? (await response.text()).trim()
                        : response.status === 404
                          ? 'This chat is no longer available.'
                          : 'Could not update the chat. Try again.',
                );
                return;
            }
            setAction(undefined);
            if (!rename && selected) {
                if (isMobile) setOpenMobile(false);
                router.visit(newAgentChat(), { replace: true });
            } else {
                router.reload({ only: ['conversations'] });
            }
        } catch {
            setError('Could not update the chat. Try again.');
        } finally {
            setBusy(false);
        }
    }

    return (
        <>
            <DropdownMenu modal={false}>
                <DropdownMenuTrigger asChild>
                    <button
                        ref={trigger}
                        type="button"
                        className="absolute inset-y-0 right-1 my-auto flex size-7 items-center justify-center rounded-md text-muted-foreground hover:bg-background hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                        aria-label={`Manage chat: ${title}`}
                    >
                        <Ellipsis className="size-4" aria-hidden />
                    </button>
                </DropdownMenuTrigger>
                <DropdownMenuContent
                    align="end"
                    onKeyDown={(event) => event.stopPropagation()}
                    onCloseAutoFocus={(event) => {
                        if (action) event.preventDefault();
                    }}
                >
                    <DropdownMenuItem onSelect={() => open('rename')}>
                        Rename
                    </DropdownMenuItem>
                    <DropdownMenuItem
                        variant="destructive"
                        onSelect={() => open('delete')}
                    >
                        Delete
                    </DropdownMenuItem>
                </DropdownMenuContent>
            </DropdownMenu>
            <Dialog
                open={!!action}
                onOpenChange={(isOpen) => {
                    if (!isOpen && !busy) setAction(undefined);
                }}
            >
                <DialogContent
                    onKeyDown={(event) => event.stopPropagation()}
                    onCloseAutoFocus={(event) => {
                        event.preventDefault();
                        trigger.current?.focus();
                    }}
                >
                    <DialogTitle>
                        {action === 'rename' ? 'Rename chat' : 'Delete chat?'}
                    </DialogTitle>
                    <DialogDescription>
                        {action === 'rename'
                            ? 'Choose the name shown in recent chats.'
                            : `“${title}” and its messages, runs, linked memories, and schedules will be permanently deleted.`}
                    </DialogDescription>
                    <form onSubmit={submit} className="space-y-4">
                        {action === 'rename' && (
                            <Input
                                aria-label="Chat name"
                                value={draft}
                                onChange={(event) =>
                                    setDraft(event.target.value)
                                }
                                required
                            />
                        )}
                        {error && (
                            <p role="alert" className="text-sm">
                                {error}
                            </p>
                        )}
                        <DialogFooter>
                            <Button
                                type="button"
                                variant="outline"
                                disabled={busy}
                                onClick={() => setAction(undefined)}
                            >
                                Cancel
                            </Button>
                            <Button
                                type="submit"
                                variant={
                                    action === 'delete'
                                        ? 'destructive'
                                        : 'default'
                                }
                                disabled={
                                    busy ||
                                    (action === 'rename' && !draft.trim())
                                }
                            >
                                {action === 'rename'
                                    ? 'Save name'
                                    : 'Delete chat'}
                            </Button>
                        </DialogFooter>
                    </form>
                </DialogContent>
            </Dialog>
        </>
    );
}
