// The Theseus logo in the color of the text around it; build/icon/trayicon.svg
// has the same ship.
export function Logo(props: { className?: string }) {
  return (
    <svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" className={props.className}>
      <rect x="9.5" y="2.7" width="5" height="5" rx="1" opacity="0.5" />
      <rect x="3.8" y="8.6" width="5" height="5" rx="1" />
      <rect x="9.5" y="8.6" width="5" height="5" rx="1" />
      <rect x="15.2" y="8.6" width="5" height="5" rx="1" />
      <path d="M1.9 14.5H22.1A.7.7 0 0 1 22.7 15.5L20.6 19.9A2.4 2.4 0 0 1 18.4 21.3H5.6A2.4 2.4 0 0 1 3.4 19.9L1.3 15.5A.7.7 0 0 1 1.9 14.5Z" />
    </svg>
  );
}
