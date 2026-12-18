import { describe, expect, test } from 'bun:test';

import {
  externalSummary,
  type ExternalToolSummary,
  filesInResult,
  firstTextArgument,
  fold,
  lastUserSeq,
  parseActionReceipt,
  previousSeq,
  stripActionProtocol,
  toolLabel,
  type ActionReceiptStyle,
  type ActionReceiptTone,
  type RawEvent,
  type Step,
} from './events';

const ev = (id: number | undefined, type: string, data: Record<string, unknown>): RawEvent =>
  id === undefined ? { data, type } : { data, id, type };

const stepsOf = (events: RawEvent[]): Step[] =>
  fold(events).items.flatMap((i) => (i.kind === 'answer' ? i.answer.steps : []));

const user = (id: number, content = 'hello') => ev(id, 'user', { content });

describe('fold', () => {
  test('a user message and its answer', () => {
    const f = fold([user(1, 'Hi'), ev(2, 'assistant', { content: 'Hello.' }), ev(3, 'status', { status: 'completed' })]);
    expect(f.items.map((i) => i.kind)).toEqual(['user', 'answer']);
    expect(f.status).toBe('completed');
    expect(lastUserSeq(f)).toBe(1);
  });

  test('deltas stream into the answer and stored text replaces them', () => {
    const live = fold([user(1), ev(undefined, 'delta', { text: 'Hel' }), ev(undefined, 'delta', { text: 'lo' })]);
    const item = live.items[1];
    if (item.kind !== 'answer') throw new Error('no answer');
    expect(item.answer.streaming).toBe('Hello');
    const done = fold([
      user(1),
      ev(undefined, 'delta', { text: 'Hel' }),
      ev(2, 'assistant', { content: 'Hello!' }),
      ev(3, 'status', { status: 'completed' }),
    ]);
    const item2 = done.items[1];
    if (item2.kind !== 'answer') throw new Error('no answer');
    expect(item2.answer.text).toBe('Hello!');
    expect(item2.answer.streaming).toBe('');
  });

  test('a retry discards the unfinished streamed text', () => {
    const f = fold([user(1), ev(undefined, 'delta', { text: 'draft' }), ev(undefined, 'retry', { attempt: 1 }), ev(undefined, 'delta', { text: 'final' })]);
    const item = f.items[1];
    if (item.kind !== 'answer') throw new Error('no answer');
    expect(item.answer.streaming).toBe('final');
  });

  test('tool calls are matched with their results', () => {
    const events = [
      user(1),
      ev(2, 'assistant', { content: '', tool_calls: [{ id: 'c1', name: 'knowledge__search', arguments: '{"query":"price"}' }] }),
      ev(3, 'tool', { tool_call_id: 'c1', content: '{"hits":2}' }),
      ev(4, 'assistant', { content: 'Two hits.' }),
      ev(5, 'status', { status: 'completed' }),
    ];
    const [step] = stepsOf(events);
    expect(step).toMatchObject({ callId: 'c1', name: 'knowledge__search', result: '{"hits":2}', state: 'done' });
  });

  test('a tool result that starts with Error: is a failed step', () => {
    const events = [
      user(1),
      ev(2, 'assistant', { content: '', tool_calls: [{ id: 'c1', name: 'sandbox__run', arguments: '{}' }] }),
      ev(3, 'tool', { tool_call_id: 'c1', content: 'Error: boom' }),
      ev(4, 'status', { status: 'failed', error: { code: 'x', message: 'boom' } }),
    ];
    expect(stepsOf(events)[0].state).toBe('failed');
    expect(fold(events).error).toBe('boom');
  });

  test('a step is waiting while its approval is open', () => {
    const events = [
      user(1),
      ev(2, 'assistant', { content: '', tool_calls: [{ id: 'c1', name: 'sandbox__write', arguments: '{"path":"a.txt"}' }] }),
      ev(3, 'status', { status: 'waiting' }),
    ];
    const f = fold(events);
    expect(f.pendingApprovals.map((s) => s.callId)).toEqual(['c1']);
    const approved = fold([...events, ev(4, 'approval', { call_id: 'c1', approved: true }), ev(5, 'status', { status: 'running' })]);
    expect(approved.pendingApprovals).toEqual([]);
    expect(stepsOf([...events, ev(4, 'approval', { call_id: 'c1', approved: true }), ev(5, 'status', { status: 'running' })])[0].state).toBe('working');
  });

  test('a declined approval is recorded on the step', () => {
    const events = [
      user(1),
      ev(2, 'assistant', { content: '', tool_calls: [{ id: 'c1', name: 'sandbox__write', arguments: '{}' }] }),
      ev(3, 'status', { status: 'waiting' }),
      ev(4, 'approval', { call_id: 'c1', approved: false }),
    ];
    expect(stepsOf(events)[0].approval).toBe(false);
  });

  test('a deferred step is in pendingApprovals while the run is running', () => {
    const events = [
      user(1),
      ev(2, 'assistant', {
        content: '',
        tool_calls: [
          { id: 'c1', name: 'sandbox__write', arguments: '{"path":"a.txt"}' },
          { id: 'c2', name: 'knowledge__search', arguments: '{"query":"price"}' },
        ],
      }),
      ev(3, 'deferred', { arguments: '{"path":"a.txt"}', call_id: 'c1', name: 'sandbox__write' }),
      ev(4, 'tool', { content: '{"hits":2}', tool_call_id: 'c2' }),
      ev(5, 'status', { status: 'running' }),
    ];
    const f = fold(events);
    expect(f.status).toBe('running');
    expect(f.pendingApprovals.map((s) => s.callId)).toEqual(['c1']);
    expect(stepsOf(events)[0]).toMatchObject({ callId: 'c1', deferred: true, state: 'waiting' });
    expect(stepsOf(events)[0].result).toBeUndefined();
  });

  test('an approval while running removes a deferred step from pendingApprovals and sets it working', () => {
    const events = [
      user(1),
      ev(2, 'assistant', { content: '', tool_calls: [{ id: 'c1', name: 'sandbox__write', arguments: '{"path":"a.txt"}' }] }),
      ev(3, 'deferred', { arguments: '{"path":"a.txt"}', call_id: 'c1', name: 'sandbox__write' }),
      ev(4, 'status', { status: 'running' }),
      ev(5, 'approval', { approved: true, call_id: 'c1' }),
    ];
    const f = fold(events);
    expect(f.pendingApprovals).toEqual([]);
    expect(stepsOf(events)[0]).toMatchObject({ approval: true, deferred: true, state: 'working' });
  });

  test('an approved notice puts the result on the original step and adds no user item', () => {
    const content = '{"files":[{"id":"f2","name":"out.xlsx","size":9,"type":"application/vnd.ms-excel"}],"done":true}';
    const events = [
      user(1),
      ev(2, 'assistant', { content: '', tool_calls: [{ id: 'c1', name: 'sandbox__write', arguments: '{"path":"a.txt"}' }] }),
      ev(3, 'deferred', { arguments: '{"path":"a.txt"}', call_id: 'c1', name: 'sandbox__write' }),
      ev(4, 'approval', { approved: true, call_id: 'c1' }),
      ev(5, 'notice', { arguments: '{"path":"a.txt"}', call_id: 'c1', content, name: 'sandbox__write', outcome: 'approved' }),
    ];
    const f = fold(events);
    expect(f.items.map((i) => i.kind)).toEqual(['user', 'answer']);
    const [step] = stepsOf(events);
    expect(step).toMatchObject({ callId: 'c1', result: content, state: 'done' });
    const answer = f.items[1];
    if (answer.kind !== 'answer') throw new Error('no answer');
    expect(answer.answer.files.map((x) => x.id)).toEqual(['f2']);
    const failed = fold([
      user(1),
      ev(2, 'assistant', { content: '', tool_calls: [{ id: 'c1', name: 'sandbox__write', arguments: '{}' }] }),
      ev(3, 'deferred', { arguments: '{}', call_id: 'c1', name: 'sandbox__write' }),
      ev(4, 'notice', { arguments: '{}', call_id: 'c1', content: 'Error: boom', name: 'sandbox__write', outcome: 'approved' }),
    ]);
    expect(failed.items.map((i) => i.kind)).toEqual(['user', 'answer']);
    expect(failed.items.flatMap((i) => (i.kind === 'answer' ? i.answer.steps : []))[0]).toMatchObject({ result: 'Error: boom', state: 'failed' });
  });

  test('a declined notice sets approval false and state failed', () => {
    const events = [
      user(1),
      ev(2, 'assistant', { content: '', tool_calls: [{ id: 'c1', name: 'sandbox__write', arguments: '{}' }] }),
      ev(3, 'deferred', { arguments: '{}', call_id: 'c1', name: 'sandbox__write' }),
      ev(4, 'notice', { arguments: '{}', call_id: 'c1', content: '', name: 'sandbox__write', outcome: 'declined' }),
    ];
    expect(stepsOf(events)[0]).toMatchObject({
      approval: false,
      result: 'Error: the user declined this call, so it did not run.',
      state: 'failed',
    });
    expect(fold(events).pendingApprovals).toEqual([]);
  });

  test('a stopped notice sets state failed', () => {
    const events = [
      user(1),
      ev(2, 'assistant', { content: '', tool_calls: [{ id: 'c1', name: 'sandbox__write', arguments: '{}' }] }),
      ev(3, 'deferred', { arguments: '{}', call_id: 'c1', name: 'sandbox__write' }),
      ev(4, 'notice', { arguments: '{}', call_id: 'c1', content: '', name: 'sandbox__write', outcome: 'stopped' }),
    ];
    expect(stepsOf(events)[0]).toMatchObject({
      result: 'Error: the run stopped before a decision, so it did not run.',
      state: 'failed',
    });
  });

  test('calls that all wait in place behave as before', () => {
    const events = [
      user(1),
      ev(2, 'assistant', { content: '', tool_calls: [{ id: 'c1', name: 'sandbox__write', arguments: '{"path":"a.txt"}' }] }),
      ev(3, 'status', { status: 'waiting' }),
    ];
    const f = fold(events);
    expect(f.status).toBe('waiting');
    expect(f.pendingApprovals.map((s) => s.callId)).toEqual(['c1']);
    const [step] = stepsOf(events);
    expect(step.state).toBe('waiting');
    expect(step.deferred).toBeUndefined();
    expect(step.result).toBeUndefined();
  });

  test('a deferred step stays waiting across a later status running event', () => {
    const events = [
      user(1),
      ev(2, 'assistant', { content: '', tool_calls: [{ id: 'c1', name: 'sandbox__write', arguments: '{}' }] }),
      ev(3, 'deferred', { arguments: '{}', call_id: 'c1', name: 'sandbox__write' }),
      ev(4, 'status', { status: 'running' }),
    ];
    expect(stepsOf(events)[0]).toMatchObject({ deferred: true, state: 'waiting' });
    expect(stepsOf(events)[0].approval).toBeUndefined();
  });

  test('runs__ask waits for answers and is not an approval', () => {
    const events = [
      user(1),
      ev(2, 'assistant', {
        content: '',
        tool_calls: [{ id: 'c1', name: 'runs__ask', arguments: '{"questions":[{"question":"Which?","options":["a","b"]}]}' }],
      }),
      ev(3, 'status', { status: 'waiting' }),
    ];
    const f = fold(events);
    expect(f.pendingApprovals).toEqual([]);
    expect(f.pendingAsk?.ask).toEqual([{ options: ['a', 'b'], question: 'Which?' }]);
  });

  test('runs__plan keeps only the latest plan', () => {
    const call = (id: number, callId: string, state: string) =>
      ev(id, 'assistant', { content: '', tool_calls: [{ id: callId, name: 'runs__plan', arguments: JSON.stringify({ steps: [{ state, title: 'One' }] }) }] });
    const f = fold([user(1), call(2, 'c1', 'todo'), ev(3, 'tool', { tool_call_id: 'c1', content: '{}' }), call(4, 'c2', 'done'), ev(5, 'tool', { tool_call_id: 'c2', content: '{}' })]);
    expect(f.plan).toEqual([{ state: 'done', title: 'One' }]);
  });

  test('goal_check advances the sequence, clears live text and adds no user item', () => {
    const events = [user(1), ev(undefined, 'delta', { text: 'draft' }), ev(2, 'goal_check', {})];
    const f = fold(events);
    expect(f.lastSeq).toBe(2);
    expect(f.items.map((i) => i.kind)).toEqual(['user', 'answer']);
    const item = f.items[1];
    if (item.kind !== 'answer') throw new Error('no answer');
    expect(item.answer.streaming).toBe('');
    const continued = fold([...events, ev(3, 'assistant', { content: 'continued' })]);
    expect(continued.lastSeq).toBe(3);
    expect(continued.items.map((i) => i.kind)).toEqual(['user', 'answer']);
    const answer = continued.items[1];
    if (answer.kind !== 'answer') throw new Error('no answer');
    expect(answer.answer.text).toBe('continued');
    expect(answer.answer.streaming).toBe('');
  });

  test('compact keeps the earlier messages and adds a marker', () => {
    const f = fold([user(1, 'old'), ev(2, 'assistant', { content: 'old answer' }), ev(3, 'compact', { summary: 'sum', messages: 2 }), user(4, 'new')]);
    expect(f.items.map((i) => i.kind)).toEqual(['user', 'answer', 'compact', 'user']);
  });

  test('files of a user message and of a tool result', () => {
    const events = [
      ev(1, 'user', { content: 'look', files: [{ id: 'f1', name: 'a.png', size: 3, type: 'image/png' }] }),
      ev(2, 'assistant', { content: '', tool_calls: [{ id: 'c1', name: 'sandbox__export', arguments: '{}' }] }),
      ev(3, 'tool', { tool_call_id: 'c1', content: '{"files":[{"id":"f2","name":"out.xlsx","size":9,"type":"application/vnd.ms-excel"}],"done":true}' }),
      ev(4, 'assistant', { content: 'made' }),
    ];
    const f = fold(events);
    const first = f.items[0];
    if (first.kind !== 'user') throw new Error('no user');
    expect(first.message.files.map((x) => x.id)).toEqual(['f1']);
    const answer = f.items[1];
    if (answer.kind !== 'answer') throw new Error('no answer');
    expect(answer.answer.files.map((x) => x.id)).toEqual(['f2']);
    expect(filesInResult('not json')).toEqual([]);
    expect(filesInResult('{"files":[{"id":"f3"}]}')).toEqual([{ id: 'f3', name: 'f3', size: 0, type: '' }]);
  });

  test('repeated stored events after a reconnect are folded once', () => {
    const f = fold([user(1), ev(2, 'assistant', { content: 'A' }), ev(2, 'assistant', { content: 'A' }), ev(3, 'status', { status: 'completed' })]);
    expect(f.items).toHaveLength(2);
    expect(f.lastSeq).toBe(3);
  });

  test('a failed run marks open steps failed and keeps the error', () => {
    const events = [
      user(1),
      ev(2, 'assistant', { content: '', tool_calls: [{ id: 'c1', name: 'web__search', arguments: '{"query":"x"}' }] }),
      ev(3, 'status', { status: 'failed', error: { code: 'model', message: 'the model is down' } }),
    ];
    const f = fold(events);
    expect(f.error).toBe('the model is down');
    expect(stepsOf(events)[0].state).toBe('failed');
  });

  test('later steps stay waiting and are no approvals', () => {
    const events = [
      user(1),
      ev(2, 'assistant', { content: '', tool_calls: [{ id: 'c1', name: 'web__read', arguments: '{"url":"https://x"}' }] }),
      ev(3, 'later', { call_id: 'c1' }),
      ev(4, 'status', { status: 'waiting' }),
    ];
    const f = fold(events);
    expect(f.pendingApprovals).toEqual([]);
    expect(stepsOf(events)[0]).toMatchObject({ later: true, state: 'waiting' });
  });

  test('an external turn folds into steps, an approval and a failed run', () => {
    const waiting = [
      user(1),
      ev(2, 'external', { turn: 'run_1:1', seq: 0, user_seq: 1 }),
      ev(3, 'assistant', { content: 'Checking.', tool_calls: [{ id: 'c1', name: 'Bash', arguments: '{"command":"ls"}' }] }),
      ev(4, 'permission', { call_id: 'c1', request: 'r1', name: 'Bash', arguments: '{"command":"ls"}' }),
      ev(5, 'status', { status: 'waiting' }),
    ];
    const f = fold(waiting);
    expect(f.items.map((i) => i.kind)).toEqual(['user', 'answer']);
    expect(f.pendingApprovals.map((s) => s.callId)).toEqual(['c1']);
    expect(stepsOf(waiting)[0]).toMatchObject({ arguments: '{"command":"ls"}', name: 'Bash', state: 'waiting' });
    const done = [
      ...waiting,
      ev(6, 'approval', { call_id: 'c1', approved: true }),
      ev(7, 'status', { status: 'running' }),
      ev(8, 'tool', { tool_call_id: 'c1', content: 'Error: boom' }),
      ev(9, 'session', { session: 'sess1' }),
      ev(10, 'assistant', { content: 'Done.' }),
      ev(11, 'status', { status: 'completed' }),
    ];
    expect(stepsOf(done)[0]).toMatchObject({ approval: true, result: 'Error: boom', state: 'failed' });
    expect(fold(done).pendingApprovals).toEqual([]);
    const failedEvents = [...waiting.slice(0, 3), ev(4, 'status', { status: 'failed', error: { code: 'external_offline', message: 'the device is offline' } })];
    const failed = fold(failedEvents);
    expect(failed.error).toBe('the device is offline');
    expect(failed.errorCode).toBe('external_offline');
    expect(stepsOf(failedEvents)[0]?.state).toBe('failed');
  });

  test('toolLabel keeps the module tool names', () => {
    expect(toolLabel('knowledge__search')).toBe('search');
    expect(toolLabel('runs__ask')).toBe('ask');
    expect(toolLabel('sandbox__run')).toBe('run');
    expect(toolLabel('plain')).toBe('plain');
    expect(toolLabel('plugins__skill')).toBe('skill');
    expect(toolLabel('plugins__find_tools')).toBe('find_tools');
  });

  test('toolLabel reads plugin services and tools', () => {
    expect(toolLabel('plugins__stock__get_price')).toBe('stock · get price');
    expect(toolLabel('plugins__my-stock__get_price')).toBe('my stock · get price');
    expect(toolLabel('plugins__shop-tools__list_orders')).toBe('shop tools · list orders');
    expect(toolLabel('plugins__change_with_tool', '{"name":"stock__get_price","arguments":{}}')).toBe('stock · get price');
    expect(toolLabel('plugins__use_tool', '{"name":"my-plugin-stock__get_price","arguments":{}}')).toBe('my plugin stock · get price');
    expect(toolLabel('plugins__use_tool', '{"name":"plugins__stock__get_price"}')).toBe('stock · get price');
    expect(toolLabel('plugins__use_tool', 'not json')).toBe('use_tool');
    expect(toolLabel('plugins__change_with_tool', '{"name":""}')).toBe('change_with_tool');
  });

  test('previousSeq and firstTextArgument', () => {
    const events = [user(2), ev(5, 'assistant', { content: 'a' }), user(9, 'b')];
    expect(previousSeq(events, 9)).toBe(5);
    expect(previousSeq(events, 2)).toBe(0);
    expect(firstTextArgument('{"path":"a.txt","content":"hi"}')).toBe('hi');
    expect(firstTextArgument('{"query":"price"}')).toBe('price');
    expect(firstTextArgument('oops')).toBe('');
  });

  test('external tool summaries name the command, the files or the compact arguments', () => {
    const cases: [name: string, args: string, summary: ExternalToolSummary][] = [
      ['Bash', '{"command":"ls -la","description":"list files"}', { kind: 'command', text: 'ls -la' }],
      ['Bash', '{"command":["ls","-la"]}', { kind: 'command', text: 'ls -la' }],
      ['Write', '{"file_path":"/tmp/a.txt","content":"hi"}', { kind: 'file', text: '/tmp/a.txt' }],
      ['Edit', '{"file_path":"a.txt","old_string":"x","new_string":"y"}', { kind: 'file', text: 'a.txt' }],
      ['MultiEdit', '{"file_path":"a.txt","edits":[{"old_string":"x","new_string":"y"}]}', { kind: 'file', text: 'a.txt' }],
      ['shell', `{"command":"/bin/bash -lc 'printf hello'","cwd":"/tmp/work"}`, { kind: 'command', text: "/bin/bash -lc 'printf hello'" }],
      ['apply_patch', `{"changes":[{"path":"/workspace/out.txt","kind":{"type":"add"},"diff":"hi\\n"}]}`, { kind: 'file', text: '/workspace/out.txt' }],
      ['apply_patch', '{"changes":[{"path":"a.txt"},{"path":"b.txt"}]}', { kind: 'file', text: 'a.txt, b.txt' }],
      ['apply_patch', '{"changes":"*** Begin Patch\\n*** Update File: src/a.ts\\n@@\\n-x\\n+y\\n*** End Patch"}', { kind: 'file', text: 'src/a.ts' }],
      ['write', '{"filePath":"src/a.ts","content":"x"}', { kind: 'file', text: 'src/a.ts' }],
      ['run_command', '{"command":"npm test","description":"run tests"}', { kind: 'command', text: 'npm test' }],
      ['grep', '{"pattern":"TODO","path":"src"}', { kind: 'other', text: 'pattern=TODO, path=src' }],
      ['mcp__docs__search', '{"query":"price","limit":5}', { kind: 'other', text: 'query=price, limit=5' }],
      ['weird', 'not json', { kind: 'other', text: 'not json' }],
      ['edit', '{}', { kind: 'file', text: '' }],
    ];
    for (const [name, args, want] of cases) expect(externalSummary(name, args), `${name} ${args}`).toEqual(want);
  });
});

describe('parseActionReceipt', () => {
  const receiptMessage = (receipt: Record<string, unknown>, prompt = 'Please proceed') =>
    `${prompt}\n<action_receipt>${JSON.stringify(receipt)}</action_receipt>`;

  test('reads every receipt style with its tone, subtitle, badge and meta', () => {
    const styles: Array<[ActionReceiptStyle, ActionReceiptTone]> = [
      ['stamp', 'success'],
      ['callout', 'info'],
      ['ticket', 'warning'],
      ['command', 'danger'],
      ['compact', 'neutral'],
    ];
    for (const [style, tone] of styles) {
      const receipt = parseActionReceipt(
        receiptMessage({
          badge: 'Reviewed',
          meta: [
            { label: 'Request', value: 'R-1042' },
            { label: 'Count', value: 3 },
          ],
          style,
          subtitle: 'Sent to the team',
          title: 'Order confirmed',
          tone,
        }),
      );
      expect(receipt).toMatchObject({
        badge: 'Reviewed',
        meta: [
          { label: 'Request', value: 'R-1042' },
          { label: 'Count', value: '3' },
        ],
        promptText: 'Please proceed',
        style,
        subtitle: 'Sent to the team',
        title: 'Order confirmed',
        tone,
      });
    }
  });

  test('reads every receipt tone', () => {
    const tones: ActionReceiptTone[] = ['neutral', 'info', 'success', 'warning', 'danger'];
    for (const tone of tones) {
      expect(parseActionReceipt(receiptMessage({ style: 'callout', title: 'Heads up', tone }))?.tone).toBe(tone);
    }
  });

  test('unknown style and tone fall back to compact and neutral', () => {
    const receipt = parseActionReceipt(receiptMessage({ style: 'poster', title: 'Done', tone: 'loud' }));
    expect(receipt).toMatchObject({ style: 'compact', title: 'Done', tone: 'neutral' });
    expect(receipt?.badge).toBeUndefined();
    expect(receipt?.subtitle).toBeUndefined();
    expect(receipt?.meta).toEqual([]);
  });

  test('a missing title falls back to the first line of the prompt text', () => {
    const receipt = parseActionReceipt('Book the flight\n<action_receipt>{"style":"ticket"}</action_receipt>');
    expect(receipt).toMatchObject({ promptText: 'Book the flight', style: 'ticket', title: 'Book the flight', tone: 'neutral' });
  });

  test('malformed receipt JSON still yields a stripped prompt with defaults', () => {
    const receipt = parseActionReceipt('Water the plants\n<action_receipt>{oops</action_receipt>');
    expect(receipt).toMatchObject({ meta: [], promptText: 'Water the plants', style: 'compact', title: 'Water the plants', tone: 'neutral' });
  });

  test('meta is coerced to strings, invalid entries are skipped and at most eight survive', () => {
    const meta = [
      { label: 'One', value: 1 },
      'stray',
      { label: 'Two', value: true },
      { value: 'no label' },
      ...Array.from({ length: 8 }, (_, i) => ({ label: `Item ${i + 3}`, value: i + 3 })),
    ];
    const receipt = parseActionReceipt(receiptMessage({ meta, title: 'Many' }));
    expect(receipt?.meta).toHaveLength(8);
    expect(receipt?.meta[0]).toEqual({ label: 'One', value: '1' });
    expect(receipt?.meta[1]).toEqual({ label: 'Two', value: 'true' });
    expect(receipt?.meta.some((field) => field.label === 'Item 10')).toBe(false);
  });

  test('a legacy custom action becomes a compact receipt from its headline and context', () => {
    const payload = JSON.stringify({
      action: {
        context: { choice: 'second', count: 2, done: true, nested: { ignored: 1 }, list: ['ignored'], extra: 'fourth', another: 'over the limit' },
        name: 'choose_option',
        surfaceId: 'card-1',
      },
      version: '1.0',
    });
    const receipt = parseActionReceipt(`I chose the second one\n<custom_action>${payload}</custom_action>`);
    expect(receipt).toMatchObject({
      badge: 'choose option',
      meta: [
        { label: 'choice', value: 'second' },
        { label: 'count', value: '2' },
        { label: 'done', value: 'true' },
        { label: 'extra', value: 'fourth' },
      ],
      promptText: 'I chose the second one',
      style: 'compact',
      title: 'I chose the second one',
      tone: 'neutral',
    });
  });

  test('a legacy action whose readable name is already in the headline gets no badge', () => {
    const payload = JSON.stringify({ action: { context: { aisle: 'window' }, name: 'pick_seat' } });
    const receipt = parseActionReceipt(`pick seat\n<inventory_action>${payload}</inventory_action>`);
    expect(receipt?.title).toBe('pick seat');
    expect(receipt?.badge).toBeUndefined();
    expect(receipt?.meta).toEqual([{ label: 'aisle', value: 'window' }]);
  });

  test('a legacy action without a headline takes its title from readable action name', () => {
    const payload = JSON.stringify({ action: { context: {}, name: 'refresh_view' } });
    const receipt = parseActionReceipt(`<refresh_action>${payload}</refresh_action>`);
    expect(receipt).toMatchObject({ promptText: '', style: 'compact', title: 'refresh view', tone: 'neutral' });
  });

  test('malformed legacy JSON keeps the headline and drops the context', () => {
    const receipt = parseActionReceipt('Review the draft\n<custom_action>{oops</custom_action>');
    expect(receipt).toMatchObject({ meta: [], promptText: 'Review the draft', style: 'compact', title: 'Review the draft', tone: 'neutral' });
    expect(receipt?.badge).toBeUndefined();
  });

  test('ordinary messages are not receipts', () => {
    expect(parseActionReceipt('Just a normal question')).toBeNull();
    expect(parseActionReceipt('')).toBeNull();
    expect(parseActionReceipt('Show me a <shortcut> example')).toBeNull();
    expect(parseActionReceipt('What does <input_action> mean here, without a close?')).toBeNull();
  });
});

describe('stripActionProtocol', () => {
  test('removes receipt and legacy action blocks and trims the result', () => {
    expect(stripActionProtocol('  Please proceed\n<action_receipt>{"title":"Done"}</action_receipt>\n')).toBe('Please proceed');
    expect(stripActionProtocol(' \nI chose it\n<custom_action>{"action":{"name":"choose"}}</custom_action>\n ')).toBe('I chose it');
    expect(stripActionProtocol('Before<custom_action>{}</custom_action>After')).toBe('BeforeAfter');
    expect(stripActionProtocol('One\n<action_receipt>{}</action_receipt>\nTwo')).toBe('One\n\nTwo');
  });

  test('leaves ordinary text alone apart from trimming', () => {
    expect(stripActionProtocol('  hello world  ')).toBe('hello world');
    expect(stripActionProtocol('Use <b>bold</b> text')).toBe('Use <b>bold</b> text');
  });
});
