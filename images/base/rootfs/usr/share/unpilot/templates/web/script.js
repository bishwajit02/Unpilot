let clicks = 0;
const btn = document.getElementById("btn");
btn.addEventListener("click", () => {
  clicks += 1;
  btn.textContent = `Clicked ${clicks} time${clicks === 1 ? "" : "s"}`;
});
