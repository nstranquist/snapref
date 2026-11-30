(()=>{
  // Default extractor: trending-page repo cards. Run it on /trending or
  // /trending/<lang> after the cards render (wait for article.Box-row).
  //
  // For other GitHub data (repo metadata, profiles, search, releases,
  // issues, file contents) use the GitHub REST API in place of a browser.
  const rows = Array.from(document.querySelectorAll('article.Box-row'));
  return rows.map(el => {
    const h2link = el.querySelector('h2 a');
    const starLink = el.querySelector('a[href*="/stargazers"]');
    const forkLink = el.querySelector('a[href*="/forks"]');
    const langEl = el.querySelector('[itemprop="programmingLanguage"]');
    const todayEl = el.querySelector('.d-inline-block.float-sm-right');
    const descEl = el.querySelector('p');
    return {
      name: h2link ? h2link.innerText.trim().replace(/\s+/g, ' ') : null,
      url: h2link ? 'https://github.com' + h2link.getAttribute('href') : null,
      stars_total: starLink ? starLink.innerText.trim() : null,
      stars_period: todayEl ? todayEl.innerText.trim() : null,
      forks: forkLink ? forkLink.innerText.trim() : null,
      language: langEl ? langEl.innerText.trim() : null,
      desc: descEl ? descEl.innerText.trim() : null,
    };
  });
})()
