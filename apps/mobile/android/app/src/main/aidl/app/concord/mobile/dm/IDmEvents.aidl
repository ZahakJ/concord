// Concord's DM service for the owner's Jayb (DM-SLICE-2026-12-01 §2, DmKeys v1).
// Copied verbatim into both repositories; change it only with the coordinator.
package app.concord.mobile.dm;

oneway interface IDmEvents {
  void changed(String conversation, long rev, boolean alert);
  void state(int state);
  void typing(String conversation, boolean on);
  void open(String conversation);                  // a notification tap, presence non-null only
}
