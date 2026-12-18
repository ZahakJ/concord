import { termPattern, termsRegex } from "./arfold.js";

let failures = 0;
const check = (what, ok) => {
  if (!ok) {
    console.error(`  FAIL ${what}`);
    failures++;
  }
};
const msg = "ذهبنا إلى المدرسة مع أحمد يوم الأربعاء، وقرأنا القُرْآن";
for (const q of ["الى المدرسه", "احمد", "أحمد", "الاربعاء", "القران", "مدرسة"]) {
  check(`"${q}" is marked in the message`, termsRegex([q], "i").test(msg));
}
check("a word that is not there is not marked", !termsRegex(["سيارة"], "i").test(msg));
check("Latin stays case-insensitive", termsRegex(["CONCORD"], "i").test("I use Concord"));
check("regex characters in a term are literal", termsRegex(["a.b"], "i").test("a.b") && !termsRegex(["a.b"], "i").test("axb"));
const parts = "قرأنا القُرْآن".split(termsRegex(["القران"]));
check("the marked run is the word as written, tashkeel included", parts[1] === "القُرْآن");
check("termPattern of plain Latin is the escaped term", termPattern("hi?") === "hi\\?");
if (failures) {
  console.error(`arfold: ${failures} failure(s)`);
  process.exit(1);
}
console.log("arfold: ok");
