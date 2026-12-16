// xterm 6 computes the commit by diffing a shared textarea on a timer.
// A 229 key (IME English/punctuation) can race the next composition and
// reuse its offsets. Handle IME events here and let xterm encode regular keys.
export function bindIME(term, node) {
  const input = term.textarea
  const preview = document.createElement('span')
  preview.className = 'term-composition'
  input.after(preview)
  let composing = false
  let processing = false
  let committed = null

  // Paste and focus changes can interrupt a preedit without compositionend.
  // Discard unfinished text. Only a matching compositionend can send it.
  function reset() {
    composing = processing = false
    committed = null
    preview.textContent = ''
    input.value = ''
  }

  function listen(type, fn) {
    node.addEventListener(
      type,
      (e) => {
        if (e.target === input) fn(e)
      },
      true,
    )
  }
  function position() {
    if (!composing) return
    preview.style.left = input.style.left
    preview.style.top = input.style.top
    preview.style.fontFamily = term.options.fontFamily
    preview.style.fontSize = term.options.fontSize + 'px'
    preview.style.lineHeight = input.style.lineHeight
  }
  term.onRender(position)
  listen('blur', reset)
  listen('keydown', (e) => {
    committed = null
    processing = e.keyCode === 229 || e.key === 'Process'
    if (processing || composing || e.isComposing) e.stopPropagation()
  })
  listen('keypress', (e) => {
    if (processing || composing || e.isComposing) e.stopPropagation()
  })
  listen('keyup', () => {
    processing = false
  })
  listen('compositionstart', (e) => {
    e.stopPropagation()
    committed = null
    composing = true
    position()
  })
  listen('compositionupdate', (e) => {
    e.stopPropagation()
    if (!composing) return
    preview.textContent = e.data
    position()
  })
  listen('compositionend', (e) => {
    e.stopPropagation()
    if (!composing) return
    reset()
    if (!e.data) return
    committed = e.data
    term.input(committed, true)
    // Some browsers send an extra insertText after compositionend.
    setTimeout(() => {
      committed = null
    }, 0)
  })
  listen('input', (e) => {
    if (composing || e.isComposing || e.inputType === 'insertCompositionText') {
      e.stopPropagation()
      return
    }
    if (
      e.inputType === 'insertFromComposition' ||
      (committed !== null && e.inputType === 'insertText' && e.data === committed)
    ) {
      e.stopPropagation()
      reset()
    } else if (processing) {
      e.stopPropagation()
      if (e.inputType === 'deleteContentBackward') term.input('\x7f', true)
      else if (e.data) term.input(e.data, true)
      reset()
    }
  })
  return reset
}
