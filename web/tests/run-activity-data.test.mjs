import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
    runSources,
    searchResults,
    stageForChild,
    toolSteps,
} from '../src/components/run-activity-data.ts';

test('projects capped research activity and legacy event payloads', () => {
    const hits = Array.from(
        { length: 4 },
        (_, i) =>
            `${i + 1}. Source ${i + 1}\n   https://example.org/${i + 1}\n   Snippet`,
    ).join('\n');
    assert.deepEqual(
        searchResults(hits)?.results.map(({ title, domain }) => [
            title,
            domain,
        ]),
        [
            ['Source 1', 'example.org'],
            ['Source 2', 'example.org'],
            ['Source 3', 'example.org'],
        ],
    );
    assert.equal(searchResults(hits)?.count, 4);
    assert.equal(searchResults(hits.padEnd(1500, 'x'))?.capped, true);
    assert.equal(searchResults('No results for "example".')?.count, 0);
    assert.equal(searchResults(''), undefined);

    const call = (url) => ({
        kind: 'model_reply',
        tool_calls: [{ id: 'reused', name: 'browse', args: { url } }],
    });
    const read = (text, is_error = false) => ({
        kind: 'tool_result',
        call_id: 'reused',
        text,
        is_error,
    });
    const page = '# Page\nhttps://example.org/final\n\nBody';
    const child = {
        id: 'run/1',
        title: 'Citation review',
        events: [call('https://example.org/redirect'), read(page)],
    };
    const events = [
        call('https://example.org/redirect'),
        read(page),
        call('https://example.net'),
        read(undefined),
        call('https://example.com'),
        read('# Failed\nhttps://example.com', true),
        call('https://example.edu'),
        read('# Unsafe\njavascript:alert(1)'),
    ];
    assert.equal(toolSteps(events)[1].result.text, undefined);
    assert.deepEqual(
        runSources({ events, children: [child] }).map(({ url }) => url),
        ['https://example.org/final'],
    );
    assert.deepEqual(
        runSources({ events: [call('https://example.net'), read(undefined)] }),
        [],
    );
    assert.equal(
        stageForChild(child, new Set(['collect', 'review'])),
        'review',
    );
    assert.equal(
        stageForChild(
            { ...child, stage: 'collect' },
            new Set(['collect', 'review']),
        ),
        'collect',
    );
});
