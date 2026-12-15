export const prefsKey = 'servmgr.terminal.v1'
export const themes = {
  night: {
    background: '#222831',
    foreground: '#d9dce1',
    cursor: '#b9c9dc',
    selectionBackground: '#41556f',
    blue: '#7ca7ff',
    green: '#8dc5a4',
    cyan: '#80c1d4',
    red: '#fb8181',
    black: '#283954',
    brightBlack: '#879bbd',
  },
  black: { background: '#07090c', foreground: '#e9eefa', cursor: '#94e0c2', selectionBackground: '#3b4c63' },
  light: {
    background: '#ffffff',
    foreground: '#192539',
    cursor: '#2b5bcc',
    selectionBackground: '#c2d7ff',
    white: '#4b5470',
    brightWhite: '#000',
    yellow: '#9c600a',
    green: '#16815c',
  },
}
export function prefs() {
  let p
  try {
    p = JSON.parse(localStorage.getItem(prefsKey))
  } catch {}
  return {
    font: Number.isSafeInteger(+p?.font) && +p.font > 0 ? +p.font : 15,
    scrollback: Number.isSafeInteger(+p?.scrollback) && +p.scrollback >= 0 ? +p.scrollback : 2500,
    theme: Object.hasOwn(themes, p?.theme) ? p.theme : 'night',
    blink: !!p?.blink,
  }
}
