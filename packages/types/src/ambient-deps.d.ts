declare module 'ws';
declare module 'async-retry' {
  export interface Options {
    retries?: number;
    factor?: number;
    minTimeout?: number;
    maxTimeout?: number;
    randomize?: boolean;
    onRetry?: (error: Error, attempt: number) => void;
  }
  export default function retry<T>(
    fn: (bail: (e: Error) => void, attemptNumber: number) => T | Promise<T>,
    opts?: Options,
  ): Promise<T>;
}
declare module 'chroma-js';
declare module 'numeral';
declare module 'ua-parser-js';
declare module 'pdf-parse';
