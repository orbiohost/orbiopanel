"use client"

import { Button } from "@orbiopanel/ui/components/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@orbiopanel/ui/components/dialog"
import { Field, FieldDescription, FieldError, FieldLabel } from "@orbiopanel/ui/components/field"
import { Input } from "@orbiopanel/ui/components/input"
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from "@orbiopanel/ui/components/sheet"
import { Spinner } from "@orbiopanel/ui/components/spinner"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { useTranslations } from "next-intl"
import dynamic from "next/dynamic"
import { useId, useState } from "react"
import { toast } from "sonner"

import { ConfirmDestructive } from "@/components/confirm-destructive"
import { useErrorMessage } from "@/hooks/use-error-message"
import { api } from "@/lib/api/client"
import { call, isApiError } from "@/lib/api/errors"
import { keys } from "@/lib/queries"

import { baseName, formatMode, modeString, nameProblem, parseMode, parentPath } from "./paths"
import { downloadUrl } from "./upload"

/** Asks for one name (new folder, new file, rename, archive, extract). */
export function NameDialog({
  title,
  description,
  label,
  initial = "",
  submitLabel,
  pending,
  onSubmit,
  onClose,
}: {
  title: string
  description?: string
  label: string
  initial?: string
  submitLabel: string
  pending: boolean
  onSubmit: (name: string) => void
  onClose: () => void
}) {
  const t = useTranslations("files")
  const id = useId()
  const [name, setName] = useState(initial)
  const [touched, setTouched] = useState(false)
  const problem = nameProblem(name)
  const show = touched && problem !== null

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <form
          className="space-y-4"
          onSubmit={(e) => {
            e.preventDefault()
            setTouched(true)
            if (problem === null) onSubmit(name)
          }}
        >
          <DialogHeader>
            <DialogTitle>{title}</DialogTitle>
            {description ? <DialogDescription>{description}</DialogDescription> : null}
          </DialogHeader>
          <Field data-invalid={show || undefined}>
            <FieldLabel htmlFor={id}>{label}</FieldLabel>
            <Input
              id={id}
              value={name}
              autoFocus
              autoComplete="off"
              spellCheck={false}
              aria-invalid={show || undefined}
              onChange={(e) => setName(e.target.value)}
              onBlur={() => setTouched(true)}
            />
            {show ? <FieldError>{t(`name_${problem}`)}</FieldError> : null}
          </Field>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              {t("cancel")}
            </Button>
            <Button type="submit" disabled={pending}>
              {pending ? <Spinner /> : null}
              {submitLabel}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

/** Changes the permission bits of one entry. */
export function PermissionsDialog({
  name,
  mode,
  pending,
  onSubmit,
  onClose,
}: {
  name: string
  mode: number
  pending: boolean
  onSubmit: (mode: number) => void
  onClose: () => void
}) {
  const t = useTranslations("files")
  const id = useId()
  const [value, setValue] = useState(formatMode(mode & 0o777))
  const parsed = parseMode(value)

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <form
          className="space-y-4"
          onSubmit={(e) => {
            e.preventDefault()
            if (parsed !== null) onSubmit(parsed)
          }}
        >
          <DialogHeader>
            <DialogTitle>{t("chmod_title")}</DialogTitle>
            <DialogDescription>{t("chmod_desc", { name })}</DialogDescription>
          </DialogHeader>
          <Field data-invalid={parsed === null || undefined}>
            <FieldLabel htmlFor={id}>{t("chmod_label")}</FieldLabel>
            <Input
              id={id}
              value={value}
              inputMode="numeric"
              autoFocus
              autoComplete="off"
              className="font-mono"
              aria-invalid={parsed === null || undefined}
              onChange={(e) => setValue(e.target.value)}
            />
            {parsed === null ? (
              <FieldError>{t("chmod_invalid")}</FieldError>
            ) : (
              <FieldDescription className="font-mono">{modeString(parsed)}</FieldDescription>
            )}
          </Field>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              {t("cancel")}
            </Button>
            <Button type="submit" disabled={pending || parsed === null}>
              {pending ? <Spinner /> : null}
              {t("chmod_submit")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

// Loaded only when a file is opened: CodeMirror and its grammars stay out
// of the file list's bundle.
const CodeEditor = dynamic(() => import("./code-editor"), {
  ssr: false,
  loading: () => (
    <div className="flex flex-1 items-center justify-center">
      <Spinner />
    </div>
  ),
})

/**
 * The code editor (CodeMirror) with the whole file. Saving sends the
 * version that was read, so a file changed elsewhere is never overwritten.
 */
export function EditorSheet({
  accountId,
  path,
  readOnly,
  onClose,
}: {
  accountId: string
  path: string
  readOnly: boolean
  onClose: () => void
}) {
  const t = useTranslations("files")
  const errorMessage = useErrorMessage()
  const qc = useQueryClient()
  const content = useQuery({
    queryKey: keys.fileContent(accountId, path),
    queryFn: () =>
      call(
        api.GET("/api/v1/accounts/{id}/files/content", {
          params: { path: { id: accountId }, query: { path } },
        }),
      ),
    gcTime: 0,
    staleTime: Infinity,
    retry: false,
  })
  // null until the user types: the loaded content (and its version) are
  // used until then, and saving updates the loaded copy.
  const [edited, setText] = useState<string | null>(null)
  const [savedVersion, setVersion] = useState<string | null>(null)
  const [confirmClose, setConfirmClose] = useState(false)
  const text = edited ?? content.data?.content ?? null
  const version = savedVersion ?? content.data?.entry.version ?? null

  const dirty = edited !== null && content.data !== undefined && edited !== content.data.content

  const save = useMutation({
    mutationFn: () =>
      call(
        api.PUT("/api/v1/accounts/{id}/files/content", {
          params: { path: { id: accountId } },
          body: { path, content: text ?? "", version: version ?? undefined },
        }),
      ),
    onSuccess: (res) => {
      setVersion(res.entry.version)
      qc.setQueryData(keys.fileContent(accountId, path), (old: typeof content.data) =>
        old ? { ...old, content: text ?? "", entry: res.entry } : old,
      )
      void qc.invalidateQueries({ queryKey: keys.files(accountId, parentPath(path)) })
      toast.success(t("saved", { name: baseName(path) }))
    },
    onError: (e) => toast.error(errorMessage(e)),
  })

  const close = () => (dirty ? setConfirmClose(true) : onClose())
  const canSave = !readOnly && dirty && !save.isPending

  return (
    <>
      <Sheet open onOpenChange={(o) => !o && close()}>
        <SheetContent
          className="flex w-full flex-col gap-0 sm:max-w-4xl"
          data-testid="file-editor"
          // Escape inside the editor belongs to it (closing search, then
          // Esc + Tab to move focus out), so it does not close the sheet.
          onEscapeKeyDown={(e) => {
            if (e.target instanceof Element && e.target.closest(".cm-editor")) e.preventDefault()
          }}
        >
          <SheetHeader>
            <SheetTitle className="font-mono text-base break-all">{path}</SheetTitle>
            <SheetDescription>
              {readOnly ? t("editor_read_only") : dirty ? t("editor_unsaved") : t("editor_hint")}
            </SheetDescription>
          </SheetHeader>
          <div className="flex min-h-0 flex-1 flex-col px-4">
            {content.isPending ? (
              <div className="flex flex-1 items-center justify-center">
                <Spinner />
              </div>
            ) : content.isError ? (
              <div className="space-y-3 py-6 text-sm" role="alert">
                <p>{errorMessage(content.error)}</p>
                {isApiError(content.error, "file_not_text") || isApiError(content.error, "file_too_large") ? (
                  <Button asChild variant="outline">
                    <a href={downloadUrl(accountId, path)} download>
                      {t("download")}
                    </a>
                  </Button>
                ) : null}
              </div>
            ) : (
              <div className="flex min-h-0 flex-1 flex-col">
                <CodeEditor
                  value={text ?? ""}
                  fileName={baseName(path)}
                  label={t("editor_label", { name: baseName(path) })}
                  readOnly={readOnly}
                  onChange={setText}
                  onSave={() => {
                    if (canSave) save.mutate()
                  }}
                />
              </div>
            )}
          </div>
          {/* The sheet's own close button (top right) asks before discarding edits. */}
          <SheetFooter className="flex-row justify-end">
            {readOnly ? null : (
              <Button onClick={() => save.mutate()} disabled={!canSave} data-testid="editor-save">
                {save.isPending ? <Spinner /> : null}
                {t("save")}
              </Button>
            )}
          </SheetFooter>
        </SheetContent>
      </Sheet>
      <ConfirmDestructive
        open={confirmClose}
        onOpenChange={setConfirmClose}
        title={t("discard_title")}
        description={t("discard_desc")}
        actionLabel={t("discard")}
        onConfirm={() => {
          setConfirmClose(false)
          onClose()
        }}
      />
    </>
  )
}
