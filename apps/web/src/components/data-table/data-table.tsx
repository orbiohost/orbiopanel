"use client"

import { Button } from "@orbiopanel/ui/components/button"
import { Checkbox } from "@orbiopanel/ui/components/checkbox"
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@orbiopanel/ui/components/empty"
import { InputGroup, InputGroupAddon, InputGroupInput } from "@orbiopanel/ui/components/input-group"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@orbiopanel/ui/components/select"
import { Skeleton } from "@orbiopanel/ui/components/skeleton"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@orbiopanel/ui/components/table"
import { cn } from "@orbiopanel/ui/lib/utils"
import {
  columnFilteringFeature,
  createColumnHelper,
  createFilteredRowModel,
  createPaginatedRowModel,
  createSortedRowModel,
  filterFn_equals,
  filterFn_includesString,
  globalFilteringFeature,
  rowPaginationFeature,
  rowSelectionFeature,
  rowSortingFeature,
  sortFn_alphanumeric,
  sortFn_datetime,
  sortFn_text,
  tableFeatures,
  useTable,
  type ColumnDef,
  type RowData,
} from "@tanstack/react-table"
import { ArrowDown, ArrowUp, ArrowUpDown, ChevronLeft, ChevronRight, Inbox, Search } from "lucide-react"
import { useTranslations } from "next-intl"
import { useId, useMemo } from "react"

// One feature set for every table in the panel: search, per-column filters,
// sorting, selection for bulk actions, and client-side pages.
export const features = tableFeatures({
  columnFilteringFeature,
  globalFilteringFeature,
  rowSortingFeature,
  rowSelectionFeature,
  rowPaginationFeature,
  filteredRowModel: createFilteredRowModel(),
  sortedRowModel: createSortedRowModel(),
  paginatedRowModel: createPaginatedRowModel(),
  filterFns: { includesString: filterFn_includesString, equals: filterFn_equals },
  sortFns: { alphanumeric: sortFn_alphanumeric, text: sortFn_text, datetime: sortFn_datetime },
})

export type Features = typeof features
// eslint-disable-next-line @typescript-eslint/no-explicit-any -- column value types differ per column
export type Columns<T extends RowData> = ColumnDef<Features, T, any>[]
export const columnHelper = <T extends RowData>() => createColumnHelper<Features, T>()

export type FilterOption = { value: string; label: string }
export type ColumnFilter = { columnId: string; label: string; options: FilterOption[] }

type Props<T extends RowData> = {
  columns: Columns<T>
  data: T[] | undefined
  getRowId: (row: T) => string
  isLoading?: boolean
  /** Accessible name for the table. */
  label: string
  searchPlaceholder?: string
  filters?: ColumnFilter[]
  /** Shown above the table while rows are selected. */
  bulkActions?: (selectedIds: string[], clear: () => void) => React.ReactNode
  canSelect?: (row: T) => boolean
  empty?: { title: string; description?: string; icon?: React.ReactNode }
  pageSize?: number
  /** Server cursor paging: shown under the table when more rows exist. */
  onLoadMore?: () => void
  loadingMore?: boolean
  toolbar?: React.ReactNode
}

export function DataTable<T extends RowData>({
  columns,
  data,
  getRowId,
  isLoading,
  label,
  searchPlaceholder,
  filters = [],
  bulkActions,
  canSelect,
  empty,
  pageSize = 10,
  onLoadMore,
  loadingMore,
  toolbar,
}: Props<T>) {
  const t = useTranslations("table")
  const searchId = useId()
  const rows = useMemo(() => data ?? [], [data])

  const allColumns = useMemo<Columns<T>>(() => {
    if (!bulkActions) return columns
    const select: Columns<T>[number] = {
      id: "_select",
      enableSorting: false,
      enableGlobalFilter: false,
      header: ({ table }) => (
        <Checkbox
          aria-label={t("select_all")}
          checked={table.getIsAllPageRowsSelected() || (table.getIsSomePageRowsSelected() && "indeterminate")}
          onCheckedChange={(v) => table.toggleAllPageRowsSelected(v === true)}
        />
      ),
      cell: ({ row }) => (
        <Checkbox
          aria-label={t("select_row")}
          checked={row.getIsSelected()}
          disabled={!row.getCanSelect()}
          onCheckedChange={(v) => row.toggleSelected(v === true)}
        />
      ),
    }
    return [select, ...columns]
  }, [bulkActions, columns, t])

  const table = useTable({
    features,
    columns: allColumns,
    data: rows,
    getRowId,
    enableRowSelection: canSelect ? (row) => canSelect(row.original) : true,
    globalFilterFn: "includesString",
    initialState: { pagination: { pageIndex: 0, pageSize } },
  })

  const selected = Object.keys(table.state.rowSelection).filter((id) => table.state.rowSelection[id])
  const visible = table.getRowModel().rows
  const filteredCount = table.getFilteredRowModel().rows.length
  const pageCount = table.getPageCount()

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-2">
        <label htmlFor={searchId} className="sr-only">
          {t("search")}
        </label>
        <InputGroup className="w-full sm:w-72">
          <InputGroupAddon>
            <Search />
          </InputGroupAddon>
          <InputGroupInput
            id={searchId}
            type="search"
            placeholder={searchPlaceholder ?? t("search")}
            value={(table.state.globalFilter as string | undefined) ?? ""}
            onChange={(e) => table.setGlobalFilter(e.target.value)}
          />
        </InputGroup>
        {filters.map((f) => {
          const col = table.getColumn(f.columnId)
          const value = (col?.getFilterValue() as string | undefined) ?? "_all"
          return (
            <Select
              key={f.columnId}
              value={value}
              onValueChange={(v) => col?.setFilterValue(v === "_all" ? undefined : v)}
            >
              <SelectTrigger className="w-auto min-w-36" aria-label={f.label}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="_all">
                  {f.label}: {t("all")}
                </SelectItem>
                {f.options.map((o) => (
                  <SelectItem key={o.value} value={o.value}>
                    {o.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          )
        })}
        <div className="ml-auto flex items-center gap-2">{toolbar}</div>
      </div>

      {bulkActions && selected.length > 0 ? (
        <div
          className="bg-muted/60 flex flex-wrap items-center gap-3 rounded-lg border px-3 py-2 text-sm"
          role="region"
          aria-label={t("bulk_actions")}
        >
          <span className="font-medium">{t("selected", { count: selected.length })}</span>
          {bulkActions(selected, () => table.resetRowSelection())}
          <Button variant="ghost" size="sm" className="ml-auto" onClick={() => table.resetRowSelection()}>
            {t("clear_selection")}
          </Button>
        </div>
      ) : null}

      <div className="bg-card overflow-hidden rounded-xl border">
        <Table aria-label={label}>
          <TableHeader>
            {table.getHeaderGroups().map((hg) => (
              <TableRow key={hg.id} className="hover:bg-transparent">
                {hg.headers.map((h) => {
                  const sort = h.column.getIsSorted()
                  const canSort = h.column.getCanSort()
                  return (
                    <TableHead
                      key={h.id}
                      className={cn(h.column.id === "_select" && "w-10")}
                      aria-sort={
                        sort === "asc"
                          ? "ascending"
                          : sort === "desc"
                            ? "descending"
                            : canSort
                              ? "none"
                              : undefined
                      }
                    >
                      {h.isPlaceholder ? null : canSort ? (
                        <button
                          type="button"
                          className="hover:text-foreground -mx-1 inline-flex items-center gap-1 rounded px-1"
                          onClick={h.column.getToggleSortingHandler()}
                        >
                          <table.FlexRender header={h} />
                          {sort === "asc" ? (
                            <ArrowUp className="size-3.5" />
                          ) : sort === "desc" ? (
                            <ArrowDown className="size-3.5" />
                          ) : (
                            <ArrowUpDown className="size-3.5 opacity-40" />
                          )}
                        </button>
                      ) : (
                        <table.FlexRender header={h} />
                      )}
                    </TableHead>
                  )
                })}
              </TableRow>
            ))}
          </TableHeader>
          <TableBody>
            {isLoading ? (
              Array.from({ length: 4 }, (_, i) => (
                <TableRow key={i} className="hover:bg-transparent">
                  {allColumns.map((_c, j) => (
                    <TableCell key={j}>
                      <Skeleton className="h-4 w-full max-w-40" />
                    </TableCell>
                  ))}
                </TableRow>
              ))
            ) : visible.length === 0 ? (
              <TableRow className="hover:bg-transparent">
                <TableCell colSpan={allColumns.length} className="p-0">
                  <Empty className="py-12">
                    <EmptyHeader>
                      <EmptyMedia variant="icon">{empty?.icon ?? <Inbox />}</EmptyMedia>
                      <EmptyTitle>
                        {rows.length > 0 ? t("no_matches") : (empty?.title ?? t("empty"))}
                      </EmptyTitle>
                      {rows.length > 0 ? (
                        <EmptyDescription>{t("no_matches_hint")}</EmptyDescription>
                      ) : empty?.description ? (
                        <EmptyDescription>{empty.description}</EmptyDescription>
                      ) : null}
                    </EmptyHeader>
                  </Empty>
                </TableCell>
              </TableRow>
            ) : (
              visible.map((row) => (
                <TableRow key={row.id} data-state={row.getIsSelected() ? "selected" : undefined}>
                  {row.getAllCells().map((cell) => (
                    <TableCell key={cell.id}>
                      <table.FlexRender cell={cell} />
                    </TableCell>
                  ))}
                </TableRow>
              ))
            )}
          </TableBody>
        </Table>
      </div>

      {!isLoading && (pageCount > 1 || onLoadMore) ? (
        <div className="text-muted-foreground flex items-center justify-between gap-2 text-sm">
          <span>{t("count", { count: filteredCount })}</span>
          <div className="flex items-center gap-2">
            {pageCount > 1 ? (
              <>
                <span>{t("page", { page: table.state.pagination.pageIndex + 1, pages: pageCount })}</span>
                <Button
                  variant="outline"
                  size="icon-sm"
                  aria-label={t("previous")}
                  disabled={!table.getCanPreviousPage()}
                  onClick={() => table.previousPage()}
                >
                  <ChevronLeft />
                </Button>
                <Button
                  variant="outline"
                  size="icon-sm"
                  aria-label={t("next")}
                  disabled={!table.getCanNextPage()}
                  onClick={() => table.nextPage()}
                >
                  <ChevronRight />
                </Button>
              </>
            ) : null}
            {onLoadMore ? (
              <Button variant="outline" size="sm" disabled={loadingMore} onClick={onLoadMore}>
                {t("load_more")}
              </Button>
            ) : null}
          </div>
        </div>
      ) : null}
    </div>
  )
}
