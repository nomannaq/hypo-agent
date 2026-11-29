import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { registerHooks } from 'node:module';
import { test } from 'node:test';
import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import ts from 'typescript';

// Node strips TypeScript in the other tests but needs JSX compiled for this one.
const componentUrl = new URL(
    '../src/components/assistant-markdown.tsx',
    import.meta.url,
);
const jsxHook = registerHooks({
    load(url, context, nextLoad) {
        if (url !== componentUrl.href) return nextLoad(url, context);
        const { outputText } = ts.transpileModule(
            readFileSync(componentUrl, 'utf8'),
            {
                compilerOptions: {
                    jsx: ts.JsxEmit.ReactJSX,
                    module: ts.ModuleKind.ESNext,
                },
            },
        );
        return { format: 'module', shortCircuit: true, source: outputText };
    },
});
const { AssistantMarkdown } = await import(componentUrl.href);
jsxHook.deregister();

test('labels fenced code, keeps inline code inline, and preserves table alignment', () => {
    const html = renderToStaticMarkup(
        createElement(AssistantMarkdown, {
            text: 'Use `sum`.\n\n```c++ example\nx += 2;\n```\n\n```\nsum\n```\n\n| Count |\n| ---: |\n| 12 |',
        }),
    );
    assert.match(html, /<p>Use <code>sum<\/code>\.<\/p>/);
    assert.match(html, /<span>c\+\+<\/span><button[^>]+aria-label="Copy code"/);
    assert.match(html, /<span>code<\/span><button/);
    assert.match(html, /<td style="text-align:right">12<\/td>/);
    assert.doesNotMatch(html, /data-live/);
});

test('marks live Markdown and keeps the existing link and image protections', () => {
    const html = renderToStaticMarkup(
        createElement(AssistantMarkdown, {
            animate: true,
            text: '[Source](https://example.org) ![Image](https://example.org/image.png) <iframe src="https://example.org"></iframe>',
        }),
    );
    assert.match(html, /data-live="true"/);
    assert.match(html, /target="_blank" rel="noopener noreferrer">Source/);
    assert.doesNotMatch(html, /<img|<iframe|image\.png/);
});
