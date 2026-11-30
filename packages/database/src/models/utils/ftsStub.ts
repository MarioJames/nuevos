export interface FtsSearchCandidateResult {
  candidates: { id: string }[];
  total: number;
}
export interface FtsSearchCandidateSource {
  ftsSearchCandidateEnabled?: boolean;
  ftsSearchCandidates: (params: Record<string, unknown>) => Promise<FtsSearchCandidateResult>;
}
export type FtsSearchBackendFilters = Record<string, unknown>;
