export const prefsKey = 'servmgr.terminal.v1'
export const themes = {
  paper: {
    background: '#fafbf1',
    foreground: '#233c33',
    cursor: '#15674e',
    selectionBackground: '#c7e4cf',
    black: '#243a30',
    brightBlack: '#546b5c',
    white: '#455e52',
    brightWhite: '#132b22',
    green: '#246a43',
    brightGreen: '#147044',
    red: '#b0352b',
    brightRed: '#bc3024',
    blue: '#275994',
    brightBlue: '#1d5f9e',
    yellow: '#905710',
    brightYellow: '#995b05',
    magenta: '#884583',
    brightMagenta: '#9c4283',
    cyan: '#086770',
    brightCyan: '#007078',
  },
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
    theme: Object.hasOwn(themes, p?.theme) ? p.theme : 'paper',
    blink: !!p?.blink,
  }
}
