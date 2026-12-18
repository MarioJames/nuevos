// Building the Markdown file of the shown version, from what the page has
// loaded. Pure: the caller words the step titles as the page shows them.

import { stripActionProtocol, type Item, type Step } from './events';

/** The loaded messages as Markdown: the title, each message under its speaker,
 * each tool step as one quoted line, and the files by name. */
export function conversationMarkdown(title: string, you: string, assistant: string, items: Item[], stepLabel: (step: Step) => string): string {
  const blocks = [`# ${title}`.trimEnd()];
  for (const item of items) {
    if (item.kind === 'user') {
      const parts = [`## ${you}`];
      const cleaned = stripActionProtocol(item.message.content);
      if (cleaned) parts.push(cleaned);
      if (item.message.files.length) parts.push(item.message.files.map((f) => f.name).join('\n'));
      blocks.push(parts.join('\n\n'));
    } else if (item.kind === 'answer') {
      const { answer } = item;
      const parts = [`## ${assistant}`];
      const lines: string[] = [];
      for (const step of answer.steps) {
        // The plan and the questions are page cards of their own, no tool steps.
        if (step.name === 'runs__plan' || step.name === 'runs__ask') continue;
        const label = stepLabel(step).trim();
        if (label) lines.push(`> ${label.replace(/\n/g, ' ')}`);
      }
      if (lines.length) parts.push(lines.join('\n'));
      const text = `${answer.text}${answer.streaming}`;
      if (text) parts.push(text);
      if (answer.files.length) parts.push(answer.files.map((f) => f.name).join('\n'));
      blocks.push(parts.join('\n\n'));
    }
  }
  return `${blocks.join('\n\n')}\n`;
}
