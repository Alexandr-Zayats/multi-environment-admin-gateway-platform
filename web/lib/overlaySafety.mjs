export function isOverlayVisuallyHidden(snapshot) {
  const opacity = Number.parseFloat(snapshot?.opacity || '1');
  return snapshot?.display === 'none' || snapshot?.visibility === 'hidden' || opacity === 0;
}

export function isPointerEventsTrap(snapshot) {
  return Boolean(
    snapshot && snapshot.pointerEvents !== 'none' && isOverlayVisuallyHidden(snapshot),
  );
}

export function countPointerEventsTraps(snapshots) {
  return (snapshots || []).filter(isPointerEventsTrap).length;
}
