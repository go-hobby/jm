package cache

import "sync"

// Cache 是一个简单的缓存结构
type Cache struct {
	data map[string]interface{}
	lock sync.RWMutex
}

// NewCache 创建一个新的缓存实例
func NewCache() *Cache {
	return &Cache{
		data: make(map[string]interface{}),
	}
}

// Set 将一个值与一个键关联
func (c *Cache) Set(key string, value interface{}) {
	c.lock.Lock()
	defer c.lock.Unlock()
	c.data[key] = value
}

func (c *Cache) Del(key string) {
	c.lock.Lock()
	defer c.lock.Unlock()
	delete(c.data, key)
}

// Get 获取与一个键关联的值
func (c *Cache) Get(key string) (interface{}, bool) {
	c.lock.RLock()
	defer c.lock.RUnlock()
	val, ok := c.data[key]
	return val, ok
}
