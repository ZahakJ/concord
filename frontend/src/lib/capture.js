// capture.js — the phone attach row's Camera and Record video.
//
// Both hand off to the phone's camera app through a file input with
// `capture` set (Composer.svelte). Camera takes a still, so it wears a still
// camera; Record video keeps the video camera, the same glyph as a call's
// video toggle, since that is what it is.
//
// On Android the WebView asks for the camera permission itself and, refused
// (now, or for good earlier), answers the input with no file: no picture,
// no camera, no word. The input then fires `cancel`, as it does when the
// person backs out of the camera app; the page asks the native side whether
// the permission is the reason, and only then says so, with the way to the
// app's settings, as the QR scanner does for the same refusal.

export const CAPTURE = {
  camera: { label: "Camera", icon: "photoCamera", title: "Take a photo and send it" },
  video: { label: "Record video", icon: "camera", title: "Film a clip and send it" },
};

// captureRefusal: what to say when a capture came back empty, given the
// native side's cameraStatus ({granted}). Nothing when the camera may be
// used (the person backed out) or when nothing could be asked.
export function captureRefusal(kind, status) {
  if (!status || status.granted !== false) return null;
  const what = kind === "video" ? "record video" : "take photos";
  return {
    text: `Camera access is off, so Concord can't ${what}. Turn it on under Permissions.`,
    action: "Open settings",
  };
}
