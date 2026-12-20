-- One sorted set per key. Only admissions in (now - window, now] count.
-- The caller supplies the Redis clock in microseconds as the local 'now'.
local key, window = KEYS[1], tonumber(ARGV[1])
redis.call('ZREMRANGEBYSCORE', key, '-inf', now - window)
local count = redis.call('ZCARD', key)
if not ARGV[2] then return count end

local limit, member = tonumber(ARGV[2]), ARGV[3]
local allowed = 0
if count < limit then
    -- Unique members keep simultaneous requests distinct.
    redis.call('ZADD', key, now, member)
    redis.call('PEXPIRE', key, math.ceil(window / 1000) + 1)
    count = count + 1
    allowed = 1
end

-- After a limit reduction, several admissions may have to expire first.
local index = math.max(0, count - limit)
local oldest = redis.call('ZRANGE', key, index, index, 'WITHSCORES')
local reset = math.ceil((tonumber(oldest[2]) + window - now) / 1000000)
return {allowed, math.max(0, limit - count), reset}
