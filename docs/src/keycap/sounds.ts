// The key sounds in public/sounds, from the button-sounds package, with the
// names shown in the sound picker of the header.
export const SOUNDS = [
  { id: 'hi75-soft', label: 'Hi75 soft' },
  { id: 'hi75-medium', label: 'Hi75 medium' },
  { id: 'hi75-hard', label: 'Hi75 hard' },
  { id: 'hi75-space', label: 'Hi75 space' },
  { id: 'halo-soft', label: 'Halo soft' },
  { id: 'halo-space', label: 'Halo space' },
  { id: 'ergo-mx', label: 'Ergo MX' },
  { id: 'uhk-soft', label: 'UHK soft' },
  { id: 'uhk-space', label: 'UHK space' },
  { id: 'asus-kbd-soft', label: 'Asus soft' },
  { id: 'sd-clicky', label: 'SD clicky' },
  { id: 'iidx', label: 'IIDX' },
] as const;

export const DEFAULT_SOUND = 'hi75-medium';

/** The picker value that mutes the keys. */
export const NO_SOUND = 'none';
