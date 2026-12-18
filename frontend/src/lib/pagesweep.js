// Imported first by main.js, so it runs before any other module of the page
// has read page storage: whatever is there that is not on the device
// allowlist is deleted (lib/pagestore.js).
import "./api.js"; // first: it adds the core's key to the allowlist
import { sweepPageStorage } from "./pagestore.js";

sweepPageStorage();
