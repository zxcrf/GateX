/**
 * Common component types
 */

export interface Column {
  key: string
  label: string
  sortable?: boolean
  class?: string
  formatter?: (value: any, row: any) => string
  /**
   * Column width in px (th and td get it as width and min-width). The actions column (key `actions`) defaults to
   * AIStack's 120; `null` leaves a column to the table layout.
   */
  width?: number | null
  /** `false` keeps the column out of the 列设置 popover (always shown). The actions column is never listed. */
  hideable?: boolean
  /** Hidden until shown in 列设置 (a column that is there for those who look for it). */
  defaultHidden?: boolean
  /** The order of the first click on the header (`asc` by default); a ranking's numbers want `desc`. */
  firstSort?: 'asc' | 'desc'
  /** What the figure means, as the header's tooltip (the header is underlined dotted). */
  help?: string
}
