import { type ComponentProps, useEffect, useRef, useState } from 'react';
import Markdown, { type Components, type ExtraProps } from 'react-markdown';
import remarkGfm from 'remark-gfm';

const components: Components = {
    a: ({ href, children }) =>
        href ? (
            <a
                href={href}
                target={/^https?:\/\/|^\/\//i.test(href) ? '_blank' : undefined}
                rel="noopener noreferrer"
            >
                {children}
            </a>
        ) : (
            children
        ),
    pre: CodeBlock,
    table: ({ children }) => (
        <div
            className="assistant-table overflow-x-auto"
            role="region"
            aria-label="Table"
            tabIndex={0}
        >
            <table>{children}</table>
        </div>
    ),
};

function CodeBlock({ children, node }: ComponentProps<'pre'> & ExtraProps) {
    const [copyLabel, setCopyLabel] = useState('Copy');
    const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
    useEffect(() => () => clearTimeout(timer.current), []);

    // Markdown renders a block as pre > code with a single text node.
    const code = node?.children[0];
    const classNames =
        code?.type === 'element' ? code.properties.className : undefined;
    const language =
        String(classNames ?? '').match(/^language-(.+)$/)?.[1] || 'code';
    const content = code?.type === 'element' ? code.children[0] : undefined;

    async function copy() {
        if (content?.type !== 'text') return;
        try {
            await navigator.clipboard.writeText(content.value);
            setCopyLabel('Copied');
        } catch {
            setCopyLabel('Copy failed');
        }
        clearTimeout(timer.current);
        timer.current = setTimeout(() => setCopyLabel('Copy'), 1600);
    }

    return (
        <div className="assistant-code">
            <div className="assistant-code-bar">
                <span>{language}</span>
                <button
                    type="button"
                    aria-label={copyLabel === 'Copy' ? 'Copy code' : copyLabel}
                    onClick={copy}
                >
                    {copyLabel}
                </button>
                <span className="sr-only" role="status">
                    {copyLabel === 'Copy' ? '' : copyLabel}
                </span>
            </div>
            <pre tabIndex={0}>{children}</pre>
        </div>
    );
}

export function AssistantMarkdown({
    text,
    animate = false,
}: {
    text: string;
    animate?: boolean;
}) {
    return (
        <div className="assistant-prose" data-live={animate || undefined}>
            <Markdown
                remarkPlugins={[remarkGfm]}
                skipHtml
                disallowedElements={['img']}
                components={components}
            >
                {text}
            </Markdown>
        </div>
    );
}
