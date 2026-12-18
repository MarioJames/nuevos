// What the external run setting needs to know, apart from drawing it.

export interface ProgramModel {
  name: string;
  protocol?: string;
}

/** The protocols each program speaks. A program not listed here takes none. */
const fits: Record<string, string[] | undefined> = {
  'claude-code': ['anthropic'],
  codex: ['responses'],
  opencode: ['anthropic', 'chat', 'responses'],
};

// The server may name a protocol as the setting does or as the relay does.
const normalize = (protocol: string) =>
  protocol === 'openai-chat' ? 'chat' : protocol === 'openai-responses' ? 'responses' : protocol;

/**
 * The models a program can reach. Without a protocol from the server every
 * model is shown, because the server may be older than this page.
 */
export function modelsForProgram<T extends ProgramModel>(models: T[], program: string): T[] {
  const wanted = fits[program];
  if (!wanted) return models;
  return models.filter((m) => !m.protocol || wanted.includes(normalize(m.protocol)));
}
