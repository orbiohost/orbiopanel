"use client"

import type { components } from "@orbiopanel/types"
import { useMutation, useQueryClient } from "@tanstack/react-query"

import { api, setCsrfToken } from "@/lib/api/client"
import { call } from "@/lib/api/errors"
import { keys } from "@/lib/queries"

type Patch = components["schemas"]["PatchInBody"]

export function useUpdateProfile() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: Patch) => call(api.PATCH("/api/v1/me", { body })),
    onSuccess: (me) => qc.setQueryData(keys.me, me),
  })
}

export function useLogout() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () => call(api.POST("/api/v1/auth/logout")),
    onSettled: (r) => {
      if (r) setCsrfToken(r.csrf_token)
      qc.clear()
      // A full load on purpose: nothing from the old session stays in memory.
      // eslint-disable-next-line @next/next/no-location-assign-relative-destination
      window.location.assign("/login")
    },
  })
}
