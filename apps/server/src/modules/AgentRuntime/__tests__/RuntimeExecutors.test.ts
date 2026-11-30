import type { AgentRuntimeContext, AgentState } from '@nuevos/agent-runtime';
import type { ModelRuntime } from '@nuevos/model-runtime';
import { describe, expect, it, vi } from 'vitest';

import { createRuntimeExecutors } from '../RuntimeExecutors';

describe('RuntimeExecutors', () => {
  it('stores the model completion text instead of the wire event stream', async () => {
    const chat = vi.fn<ModelRuntime['chat']>(async (_payload, options) => {
      return new Response(new ReadableStream({
        async start(controller) {
          controller.enqueue(new TextEncoder().encode('event: text\ndata: "answer"\n\n'));
          await options?.callback?.onFinal?.({ text: 'answer' });
          controller.close();
        },
      }));
    });

    const { call_llm } = createRuntimeExecutors({
      model: 'test-model',
      modelRuntime: { chat } as unknown as ModelRuntime,
      operationId: 'operation',
      provider: 'openai',
    });
    const state = { messages: [{ content: 'question', role: 'user' }], operationId: 'operation' };
    const result = await call_llm!(
      { payload: { messages: state.messages }, type: 'call_llm' },
      state as AgentState,
      {} as AgentRuntimeContext,
    );

    expect(result.newState.messages.at(-1)).toEqual({ content: 'answer', role: 'assistant' });
    expect(result.nextContext).toMatchObject({ phase: 'llm_result' });
  });
});
