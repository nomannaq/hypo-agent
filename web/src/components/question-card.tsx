import { useState } from 'react';
import { MessageCircleQuestion } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';

export type QuestionStatus = 'pending' | 'sending' | 'answered' | 'skipped';

// The agent's ask_user question: suggested answers as buttons, a free-text
// answer, or skip. Once answered it shows the answer the agent got.
export function QuestionCard({
    question,
    options = [],
    status,
    answer,
    onAnswer,
    onSkip,
}: {
    question: string;
    options?: string[];
    status: QuestionStatus;
    answer?: string;
    onAnswer: (answer: string) => void;
    onSkip: () => void;
}) {
    const [text, setText] = useState('');
    const open = status === 'pending';
    const active = open || status === 'sending';

    return (
        <div
            aria-busy={status === 'sending'}
            className={
                active
                    ? 'rounded-xl bg-teal-500/7 p-4 ring-1 ring-teal-600/20 ring-inset'
                    : 'rounded-xl bg-muted/35 p-4 ring-1 ring-border/70 ring-inset'
            }
        >
            <p className="flex items-center gap-1.5 text-xs font-medium text-teal-800 dark:text-teal-300">
                <MessageCircleQuestion aria-hidden="true" className="size-4" />
                {active ? 'The agent is asking' : 'The agent asked'}
            </p>
            <p className="mt-2 text-sm leading-relaxed font-medium [overflow-wrap:anywhere]">
                {question}
            </p>
            {status === 'answered' && (
                <p className="mt-2 text-sm text-muted-foreground">
                    You answered:{' '}
                    <span className="text-foreground">{answer}</span>
                </p>
            )}
            {status === 'skipped' && (
                <p className="mt-2 text-sm text-muted-foreground">
                    Not answered{answer ? ` (${answer})` : ''}.
                </p>
            )}
            {active && (
                <form
                    className="mt-3 flex flex-col gap-2"
                    onSubmit={(e) => {
                        e.preventDefault();
                        if (text.trim()) onAnswer(text.trim());
                    }}
                >
                    {options.length > 0 && (
                        <div className="flex flex-wrap gap-2">
                            {options.map((o) => (
                                <Button
                                    key={o}
                                    type="button"
                                    variant="outline"
                                    size="sm"
                                    className="h-auto min-h-8 max-w-full border-teal-600/20 bg-background/65 py-1.5 text-left [overflow-wrap:anywhere] whitespace-normal hover:bg-teal-500/12 focus-visible:ring-teal-500/50"
                                    disabled={!open}
                                    onClick={() => onAnswer(o)}
                                >
                                    {o}
                                </Button>
                            ))}
                        </div>
                    )}
                    <div className="flex flex-wrap gap-2">
                        <Input
                            className="min-w-0 flex-1 basis-36 bg-background/65 focus-visible:ring-teal-500/50"
                            value={text}
                            onChange={(e) => setText(e.target.value)}
                            placeholder={
                                options.length
                                    ? 'Or write your own answer…'
                                    : 'Your answer…'
                            }
                            disabled={!open}
                            aria-label="Your answer"
                        />
                        <Button
                            type="submit"
                            className="bg-teal-700 text-white hover:bg-teal-800 focus-visible:ring-teal-500/50 dark:bg-teal-300 dark:text-teal-950 dark:hover:bg-teal-200"
                            disabled={!open || !text.trim()}
                        >
                            Send
                        </Button>
                        <Button
                            type="button"
                            variant="ghost"
                            disabled={!open}
                            onClick={onSkip}
                        >
                            Skip
                        </Button>
                    </div>
                </form>
            )}
        </div>
    );
}
