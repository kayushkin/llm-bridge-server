const iconPaths = {
  previous: 'M15 5l-7 7 7 7',
  next: 'M9 5l7 7-7 7',
  open: 'M6 9l6 6 6-6',
  close: 'M5 5l14 14M19 5L5 19',
  download: 'M12 3v12m-5-5 5 5 5-5M4 15v5h16v-5',
  original: 'M14 4h6v6M20 4L10 14M10 5H4v15h15v-6',
  compare: 'M3 4h18v16H3zM12 4v16',
  oneAtATime: 'M7 3h14v13H7zM3 8v13h14',
  swap: 'M4 8h15m-4-4 4 4-4 4M20 16H5m4-4-4 4 4 4',
  together: 'M10 14a4 4 0 006 0l3-3a4 4 0 00-6-6l-1 1M14 10a4 4 0 00-6 0l-3 3a4 4 0 006 6l1-1',
  mention: 'M4 5h16v11H10l-5 4v-4H4zM8 9h8M8 12h5',
  thumbnails: 'M2 6h5v12H2zM10 6h4v12h-4zM17 6h5v12h-5z',
  plus: 'M5 12h14M12 5v14',
  minus: 'M5 12h14',
  markUp: 'M4 20l1-5L16 4l4 4L9 19zM14 6l4 4',
  attach: 'M20 11l-8.5 8.5a5 5 0 01-7-7L13 4a3.3 3.3 0 014.7 4.7l-8.4 8.4a1.7 1.7 0 01-2.4-2.4L14.5 7',
}

/** The drawn icons of the picture viewer and the side-by-side view. */
export function GalleryIcon({ name }: { name: keyof typeof iconPaths }) {
  return (
    <svg aria-hidden="true" width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor"
      strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
      <path d={iconPaths[name]} />
    </svg>
  )
}
