import { useQueries, useQuery, type UseQueryOptions } from '@tanstack/react-query';

import type {
  ApiEnvironment,
  ApiService,
  AdminUI,
  AdminUIInventoryItem,
  DatabaseInventoryItem,
  DiscoveryDiagnostics,
  EnvironmentHealth,
  OperationalStatus,
  ProxyRoutes,
  QueueInventoryItem,
  ServiceInventoryItem,
} from '../types/environment';
import {
  getAdminUIInventory,
  getDatabaseInventory,
  getEnvironmentPods,
  getDiscoveryDiagnostics,
  getEnvironment,
  getEnvironmentHealth,
  getEnvironmentAdminUIs,
  getEnvironmentServices,
  getEnvironmentsHealth,
  getEnvironments,
  getOperationalStatus,
  getProxyRoutes,
  getQueueInventory,
  getServiceInventory,
} from './api';

export const environmentsQueryKey = ['environments'];
const realtimeFallbackRefetchMs = 60000;

export const useEnvironments = () =>
  useQuery<ApiEnvironment[]>({
    queryKey: environmentsQueryKey,
    queryFn: ({ signal }) => getEnvironments(signal),
    refetchInterval: realtimeFallbackRefetchMs,
  });

export const useEnvironmentServices = (environmentName: string | undefined) =>
  useQuery<ApiService[]>({
    queryKey: ['environment', 'services', environmentName || ''],
    queryFn: ({ signal }) => {
      if (!environmentName) {
        return Promise.resolve([] as ApiService[]);
      }
      return getEnvironmentServices(environmentName, signal);
    },
    enabled: Boolean(environmentName),
    refetchInterval: realtimeFallbackRefetchMs,
  });

export const useEnvironmentsHealth = () =>
  useQuery<EnvironmentHealth[]>({
    queryKey: ['environments', 'health'],
    queryFn: ({ signal }) => getEnvironmentsHealth(signal),
    refetchInterval: realtimeFallbackRefetchMs,
  });

export const useEnvironmentHealth = (environmentName: string | undefined) =>
  useQuery<EnvironmentHealth>({
    queryKey: ['environment', 'health', environmentName || ''],
    queryFn: ({ signal }) => {
      if (!environmentName) {
        return Promise.reject(new Error('Environment name is required'));
      }
      return getEnvironmentHealth(environmentName, signal);
    },
    enabled: Boolean(environmentName),
    refetchInterval: realtimeFallbackRefetchMs,
  });

export const useEnvironment = (environmentName: string | undefined) =>
  useQuery<ApiEnvironment>({
    queryKey: ['environment', environmentName || ''],
    queryFn: ({ signal }) => {
      if (!environmentName) {
        return Promise.reject(new Error('Environment name is required'));
      }

      return getEnvironment(environmentName, signal);
    },
    enabled: Boolean(environmentName),
    retry: (failureCount, error) => {
      if (error && typeof error === 'object' && 'status' in error && error.status === 404) {
        return false;
      }
      return failureCount < 3;
    },
    retryDelay: 1000,
  });

export const useProxyRoutes = () =>
  useQuery<ProxyRoutes>({
    queryKey: ['proxy', 'routes'],
    queryFn: ({ signal }) => getProxyRoutes(signal),
    refetchInterval: realtimeFallbackRefetchMs,
  });

export const useAdminUIInventory = () =>
  useQuery<AdminUIInventoryItem[]>({
    queryKey: ['inventory', 'admin-uis'],
    queryFn: ({ signal }) => getAdminUIInventory(signal),
    refetchInterval: realtimeFallbackRefetchMs,
  });

export const useDatabaseInventory = () =>
  useQuery<DatabaseInventoryItem[]>({
    queryKey: ['inventory', 'databases'],
    queryFn: ({ signal }) => getDatabaseInventory(signal),
    refetchInterval: realtimeFallbackRefetchMs,
  });

export const useQueueInventory = () =>
  useQuery<QueueInventoryItem[]>({
    queryKey: ['inventory', 'queues'],
    queryFn: ({ signal }) => getQueueInventory(signal),
    refetchInterval: realtimeFallbackRefetchMs,
  });

export const useServiceInventory = () =>
  useQuery<ServiceInventoryItem[]>({
    queryKey: ['inventory', 'services'],
    queryFn: ({ signal }) => getServiceInventory(signal),
    refetchInterval: realtimeFallbackRefetchMs,
  });

export const useDiscoveryDiagnostics = () =>
  useQuery<DiscoveryDiagnostics>({
    queryKey: ['discovery', 'diagnostics'],
    queryFn: ({ signal }) => getDiscoveryDiagnostics(signal),
    refetchInterval: realtimeFallbackRefetchMs,
    retry: false,
  });

export const useOperationalStatus = () =>
  useQuery<OperationalStatus>({
    queryKey: ['operational', 'status'],
    queryFn: ({ signal }) => getOperationalStatus(signal),
    refetchInterval: realtimeFallbackRefetchMs,
  });

export const useEnvironmentAdminUIs = (environmentName: string | undefined) =>
  useQuery<AdminUI[]>({
    queryKey: ['environment', 'admin-uis', environmentName || ''],
    queryFn: ({ signal }) => {
      if (!environmentName) {
        return Promise.resolve([] as AdminUI[]);
      }
      return getEnvironmentAdminUIs(environmentName, signal);
    },
    enabled: Boolean(environmentName),
    refetchInterval: realtimeFallbackRefetchMs,
  });

export const useEnvironmentPods = (environmentName: string | undefined) =>
  useQuery({
    queryKey: ['environment', 'pods', environmentName || ''],
    queryFn: ({ signal }) => {
      if (!environmentName) {
        return Promise.resolve([]);
      }
      return getEnvironmentPods(environmentName, signal);
    },
    enabled: Boolean(environmentName),
    refetchInterval: realtimeFallbackRefetchMs,
    retry: (failureCount, error) => {
      if (
        error &&
        typeof error === 'object' &&
        'status' in error &&
        (error.status === 401 || error.status === 403 || error.status === 404)
      ) {
        return false;
      }
      return failureCount < 3;
    },
    retryDelay: 1000,
  });

export const useServicesForEnvironments = (environmentNames: string[]) =>
  useQueries({
    queries: environmentNames.map(
      (environmentName) =>
        ({
          queryKey: ['environment', 'services', environmentName] as const,
          queryFn: ({ signal }) => getEnvironmentServices(environmentName, signal),
          enabled: Boolean(environmentName),
          refetchInterval: realtimeFallbackRefetchMs,
          meta: { environmentName },
        }) satisfies UseQueryOptions<ApiService[], Error>,
    ),
  });
