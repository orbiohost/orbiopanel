"use client"

import { useInfiniteQuery } from "@tanstack/react-query"

type Page<T> = { items: T[] | null; next_cursor?: string }

/** Server cursor paging ("Load more") for the history-style lists. */
export function useCursorList<T>(
  key: readonly unknown[],
  fetchPage: (before: string | undefined) => Promise<Page<T>>,
) {
  const q = useInfiniteQuery({
    queryKey: key,
    queryFn: ({ pageParam }) => fetchPage(pageParam),
    initialPageParam: undefined as string | undefined,
    // The API sends "" when there is no next page.
    getNextPageParam: (last) => (last.next_cursor === "" ? undefined : last.next_cursor),
  })
  const items = q.data?.pages.flatMap((p) => p.items ?? [])
  return { ...q, items }
}
