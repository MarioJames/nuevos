import { describe, expect, test } from 'bun:test';

import { conversationMarkdown } from './export';
import { fold, type RawEvent, type Step } from './events';

const ev = (id: number, type: string, data: Record<string, unknown>): RawEvent => ({ data, id, type });

const label = (s: Step) => `Used ${s.name}`;

describe('conversationMarkdown', () => {
  test('title, speakers, steps, text and files', () => {
    const events = [
      ev(1, 'user', { content: 'Look at this', files: [{ id: 'f1', name: 'a.png', size: 3, type: 'image/png' }] }),
      ev(2, 'assistant', {
        content: '',
        tool_calls: [
          { id: 'c1', name: 'knowledge__search', arguments: '{"query":"price"}' },
          { id: 'c2', name: 'runs__plan', arguments: '{"steps":[{"state":"todo","title":"One"}]}' },
        ],
      }),
      ev(3, 'tool', { content: '{"files":[{"id":"f2","name":"out.xlsx","size":9,"type":"application/vnd.ms-excel"}]}', tool_call_id: 'c1' }),
      ev(4, 'assistant', { content: 'Here is the result.' }),
      ev(5, 'user', { content: 'Thanks' }),
    ];
    const md = conversationMarkdown('My chat', 'You', 'General assistant', fold(events).items, label);
    expect(md).toBe(
      [
        '# My chat',
        '',
        '## You',
        '',
        'Look at this',
        '',
        'a.png',
        '',
        '## General assistant',
        '',
        '> Used knowledge__search',
        '',
        'Here is the result.',
        '',
        'out.xlsx',
        '',
        '## You',
        '',
        'Thanks',
        '',
      ].join('\n'),
    );
  });

  test('streamed text follows the stored text, and an empty title stays short', () => {
    const events = [ev(1, 'user', { content: 'Hi' }), { data: { text: 'Hello' }, type: 'delta' }];
    const md = conversationMarkdown('', '你', '通用助理', fold(events).items, label);
    expect(md).toContain('#\n\n## 你\n\nHi\n\n## 通用助理\n\nHello\n');
  });

  test('a step label on several lines becomes one quoted line', () => {
    const items = fold([
      ev(1, 'user', { content: 'Go' }),
      ev(2, 'assistant', { content: '', tool_calls: [{ id: 'c1', name: 'sandbox__run', arguments: '{}' }] }),
    ]).items;
    const md = conversationMarkdown('T', 'You', 'Assistant', items, () => 'first\nsecond');
    expect(md).toContain('> first second');
    expect(md).not.toContain('> second');
  });
});
