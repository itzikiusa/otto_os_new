SELECT {cols}, kind, class, count() AS n FROM k8s_events
         WHERE kind IN ('restart', 'churn') AND {r}{f}
         GROUP BY {cols}, kind, class