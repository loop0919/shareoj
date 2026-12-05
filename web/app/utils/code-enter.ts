import { closeCompletion, completionStatus, selectedCompletion } from '@codemirror/autocomplete'
import { insertNewlineAndIndent } from '@codemirror/commands'
import { CharCategory, Prec, type StateCommand } from '@codemirror/state'
import { keymap, type Command } from '@codemirror/view'

// With the cursor in a line's indentation, Enter moves the line down unchanged. The default
// re-indents the moved text, and Python put a line that follows a block into the block (issue #39).
const enterKeepsLine: StateCommand = ({ state, dispatch }) => {
  const cursor = state.selection.main
  if (state.readOnly || state.selection.ranges.length > 1 || !cursor.empty) return false
  const line = state.doc.lineAt(cursor.head)
  const indent = /^\s*/.exec(line.text)![0].length
  if (indent === line.length || cursor.head > line.from + indent) return false
  dispatch(state.update({
    changes: { from: line.from, insert: state.lineBreak },
    selection: { anchor: cursor.head + state.lineBreak.length },
    scrollIntoView: true, userEvent: 'input',
  }))
  return true
}

// Enter after a whole name starts a new line instead of picking that same name from the list,
// which would only swallow the key.
const enterAfterWholeName: Command = view => {
  const { state } = view
  const option = completionStatus(state) === 'active' ? selectedCompletion(state) : null
  if (!option || option.apply !== undefined) return false
  const end = state.selection.main.head
  const start = end - option.label.length
  if (state.sliceDoc(start, end) !== option.label) return false
  if (start > 0 && state.charCategorizer(start)(state.sliceDoc(start - 1, start)) === CharCategory.Word) return false
  closeCompletion(view)
  return insertNewlineAndIndent(view)
}

// Put this before basicSetup: the first keymap has to run before the completion list takes Enter.
export const codeEnter = [
  Prec.highest(keymap.of([{ key: 'Enter', run: enterAfterWholeName }])),
  Prec.high(keymap.of([{ key: 'Enter', run: enterKeepsLine }])),
]
