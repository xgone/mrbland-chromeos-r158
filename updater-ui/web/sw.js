// 轻量 Service Worker：支持 ChromeOS PWA 独立窗口安装，所有请求直连本机回环服务不缓存动态数据
self.addEventListener('install', (event) => {
  self.skipWaiting();
});

self.addEventListener('activate', (event) => {
  event.waitUntil(self.clients.claim());
});

self.addEventListener('fetch', (event) => {
  event.respondWith(fetch(event.request));
});
