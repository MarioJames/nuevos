// What the external run setting needs to know, apart from drawing it.

export interface ProgramModel {
  name: string;
  protocol?: string;
}

// The server may name a protocol as the setting does or as the relay does.
const normalize = (protocol: string) =>
  protocol === 'openai-chat' ? 'chat' : protocol === 'openai-responses' ? 'responses' : protocol;

/**
 * The models a program can reach. Without protocols from the server every
 * model is shown, because the server may be older than this page. A program
 * that speaks no protocol, such as one that only uses a signed-in account,
 * reaches no models this way.
 */
export function modelsForProgram<T extends ProgramModel>(
  models: T[],
  program?: { protocols?: string[] } | string[] | null,
): T[] {
  const wanted = Array.isArray(program) ? program : program?.protocols;
  if (!wanted) return models;
  if (!wanted.length) return [];
  const speaks = wanted.map(normalize);
  return models.filter((m) => !m.protocol || speaks.includes(normalize(m.protocol)));
}
