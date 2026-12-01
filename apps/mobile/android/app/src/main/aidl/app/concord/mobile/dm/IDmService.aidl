// Concord's DM service for the owner's Jayb (DM-SLICE-2026-12-01 §2, DmKeys v1).
// Copied verbatim into both repositories; change it only with the coordinator.
package app.concord.mobile.dm;

import android.os.Bundle;
import android.os.ParcelFileDescriptor;
import app.concord.mobile.dm.IDmEvents;

interface IDmService {
  Bundle hello(int clientVersion);                 // v, state; never blocks on the Keystore
  void attach(IDmEvents events);
  void presence(String front);                     // null, "", or a conversation id
  List<Bundle> conversations();                    // at most 200
  Bundle page(String conversation, String before, int limit);
  Bundle send(String conversation, String text, String replyTo, String dir, String sendId);  // queued or refused
  void markRead(String conversation, long atMs);
  void typing(String conversation, boolean on);
  Bundle thumb(String conversation, String message, int index);              // JPEG bytes, <= 32 KiB
  ParcelFileDescriptor image(String conversation, String message, int index); // pipe, JPEG, <= 2 MiB
}
